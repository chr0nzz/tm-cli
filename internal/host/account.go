package host

import (
	"fmt"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
)

type Account struct {
	Name   string
	Home   string
	UID    uint32
	GID    uint32
	Groups []uint32
}

func (a Account) IsRoot() bool { return a.UID == 0 }

var (
	LookupAccount   = lookupAccount
	LookupAccountID = lookupAccountID
)

func lookupAccountID(uid string) (Account, error) {
	u, err := user.LookupId(uid)
	if err != nil {
		u, err = getentUser(uid)
	}
	if err != nil || u.Uid != uid {
		return Account{}, fmt.Errorf("unknown user id %q", uid)
	}
	return accountFor(u)
}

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
	return accountFor(u)
}

func accountFor(u *user.User) (Account, error) {
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return Account{}, fmt.Errorf("user %q has no numeric id", u.Username)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return Account{}, fmt.Errorf("user %q has no numeric group", u.Username)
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
