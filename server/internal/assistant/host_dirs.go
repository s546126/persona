package assistant

import (
	"context"
	"path"
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
)

// A host directory holds a whole machine's worth of unrelated work rather than one project: the home, "/", the
// temporary directories. A task started there shares a launch point with every other job on that machine, not a
// checkout, so two maintenance jobs in ~ are no more alike than any two jobs on the machine, and ~ is not the project
// of every repository below it. The duplicate, reuse and overlap checks therefore never count a host directory as a
// shared working directory; a repository or any other folder keeps that signal as before.

// hostDir is whether dir, on a machine whose home is home (real: the same with its links followed; either may be
// unknown), is a host directory: the home itself (also written "~"), "/", /home, /Users, /root, /tmp, /var/tmp, a
// directory right under /home or /Users (a home when the machine's is unknown), a Windows drive's or share's root,
// C:\Users and a directory right under it.
func hostDir(dir, home, real string) bool {
	dir = strings.TrimSpace(dir)
	switch dir {
	case "":
		return false
	case "~", "~/", `~\`:
		return true
	}
	if !proto.NodeAbs(dir) {
		return false
	}
	key := proto.NodeKey(dir)
	for _, h := range []string{home, real} {
		if h = strings.TrimSpace(h); proto.NodeAbs(h) && key == proto.NodeKey(h) {
			return true
		}
	}
	if proto.WindowsPath(key) {
		// The key is upper-case: C:\, C:\USERS, C:\USERS\ME; \\SERVER\SHARE.
		if share, ok := strings.CutPrefix(key, `\\`); ok {
			return strings.Count(share, `\`) == 1
		}
		parts := strings.FieldsFunc(key[len(`C:\`):], func(r rune) bool { return r == '\\' })
		return len(parts) == 0 || parts[0] == "USERS" && len(parts) <= 2
	}
	switch key {
	case "/", "/home", "/Users", "/root", "/tmp", "/var/tmp":
		return true
	}
	parent := path.Dir(key)
	return parent == "/home" || parent == "/Users"
}

// hostDirs judges directories by hostDir on the machines s knows (by id, name or ssh alias), reading the machine list
// at most once, and only for an absolute directory. An unknown machine is judged without its home, which "~",
// /home/<name> and /Users/<name> still cover. The result is for one caller's goroutine.
func (s *Service) hostDirs(ctx context.Context) func(machine, dir string) bool {
	var devices []Device
	read := false
	return hostDirsOf(func() []Device {
		if !read {
			devices, read = s.devices(ctx), true
		}
		return devices
	})
}

// hostDirsIn is hostDirs on a machine list already read.
func hostDirsIn(devices []Device) func(machine, dir string) bool {
	return hostDirsOf(func() []Device { return devices })
}

func hostDirsOf(list func() []Device) func(machine, dir string) bool {
	homes := map[string][2]string{}
	return func(machine, dir string) bool {
		dir = strings.TrimSpace(dir)
		if !proto.NodeAbs(dir) { // "~" or nothing: no home needed
			return hostDir(dir, "", "")
		}
		machine = strings.TrimSpace(machine)
		h, ok := homes[machine]
		if !ok {
			if machine != "" {
				if m, found := machineNamed(list(), machine); found {
					h = [2]string{m.Home, m.HomeReal}
				}
			}
			homes[machine] = h
		}
		return hostDir(dir, h[0], h[1])
	}
}

// sharedWorkDir: a and b are one working directory or one inside the other (dirsOverlap), and neither is a host
// directory (isHost tells, for a's and b's machines).
func sharedWorkDir(isHost func(machine, dir string) bool, machineA, a, machineB, b string) bool {
	return dirsOverlap(a, b) && !isHost(machineA, a) && !isHost(machineB, b)
}

// homelessHostDir is hostDir for a directory whose machine's home is unknown.
func homelessHostDir(_, dir string) bool { return hostDir(dir, "", "") }
