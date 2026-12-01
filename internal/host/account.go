package host

import (
	"fmt"
	"io/fs"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type Account struct {
	Name   string
	Home   string
	UID    uint32
	GID    uint32
	Groups []uint32
}

func (a Account) IsRoot() bool { return a.UID == 0 }

var LookupAccount = lookupAccount

func lookupAccount(name string) (Account, error) {
	if name == "" || strings.HasPrefix(name, "-") {
		return Account{}, fmt.Errorf("unknown user %q", name)
	}
	u, err := user.Lookup(name)
	if err != nil {
		if _, perr := strconv.ParseUint(name, 10, 32); perr == nil {
			u, err = user.LookupId(name)
		}
	}
	if err != nil {
		u, err = getentUser(name)
	}
	if err != nil {
		return Account{}, fmt.Errorf("unknown user %q", name)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return Account{}, fmt.Errorf("user %q has no numeric id", name)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return Account{}, fmt.Errorf("user %q has no numeric group", name)
	}
	acct := Account{Name: u.Username, Home: u.HomeDir, UID: uint32(uid), GID: uint32(gid)}
	if acct.Home == "" {
		acct.Home = "/"
	}
	acct.Groups = accountGroups(u, acct.GID)
	return acct, nil
}

func getentUser(name string) (*user.User, error) {
	out, err := exec.Command("getent", "passwd", name).Output()
	if err != nil {
		return nil, err
	}
	f := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(f) < 7 || f[0] == "" {
		return nil, fmt.Errorf("unexpected getent output for %q", name)
	}
	return &user.User{Username: f[0], Uid: f[2], Gid: f[3], HomeDir: f[5]}, nil
}

func accountGroups(u *user.User, primary uint32) []uint32 {
	var ids []string
	if out, err := exec.Command("id", "-G", u.Username).Output(); err == nil {
		ids = strings.Fields(string(out))
	} else if listed, err := u.GroupIds(); err == nil {
		ids = listed
	}
	groups := []uint32{primary}
	for _, id := range ids {
		gid, err := strconv.ParseUint(id, 10, 32)
		if err != nil || uint32(gid) == primary {
			continue
		}
		groups = append(groups, uint32(gid))
	}
	return groups
}

func TreeOwnedBy(root string, uid uint32) bool {
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
			return fs.ErrPermission
		}
		return nil
	})
	return err == nil
}
