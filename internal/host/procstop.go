package host

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	procDir  = "/proc"
	signalAs = func(user string, targets []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		args := append([]string{"-n", "-u", user, "kill", "-TERM", "--"}, targets...)
		if err := Command(ctx, "sudo", args...).Run(); err == nil {
			return nil
		}
		return Command(ctx, "sudo", append([]string{"-n", "kill", "-TERM", "--"}, targets...)...).Run()
	}
)

type procEntry struct {
	ppid, session int
}

func readProcs() map[int]procEntry {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return nil
	}
	out := map[int]procEntry{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(procDir, e.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(data)
		i := strings.LastIndex(s, ")")
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 4 {
			continue
		}
		ppid, err1 := strconv.Atoi(f[1])
		sid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			continue
		}
		out[pid] = procEntry{ppid: ppid, session: sid}
	}
	return out
}

func buildTargets(root int, procs map[int]procEntry) []string {
	children := map[int][]int{}
	for pid, p := range procs {
		children[p.ppid] = append(children[p.ppid], pid)
	}
	var below []int
	queue := append([]int{}, children[root]...)
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		below = append(below, pid)
		queue = append(queue, children[pid]...)
	}
	var targets []string
	for _, pid := range below {
		if procs[pid].session == pid {
			targets = append(targets, "-"+strconv.Itoa(pid))
		}
	}
	for _, pid := range below {
		targets = append(targets, strconv.Itoa(pid))
	}
	return targets
}

func stopBuild(pid int, user string) error {
	if targets := buildTargets(pid, readProcs()); len(targets) > 0 {
		_ = signalAs(user, targets)
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}
