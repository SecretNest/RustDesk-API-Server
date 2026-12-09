package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
)

// unprivilegedID is the "nonroot" user and group of the runtime image.
const unprivilegedID = 65532

// runAs decides which user the server should become when it was started as root, from
// the owner of the data directory. Running as that owner makes a host directory the user
// mounted work as it is, and keeps the files in it theirs. A directory owned by root is
// taken over for the unprivileged user instead, because the server never stays root.
func runAs(dirUID, dirGID int) (uid, gid int, takeOwnership bool) {
	if dirUID == 0 {
		return unprivilegedID, unprivilegedID, true
	}
	return dirUID, dirGID, false
}

// dropPrivileges gives up root, if the process has it, before anything is opened or
// served. Started as any other user (docker run --user, a rootless runtime) it does
// nothing: the process cannot change who it is, and does not need to.
func dropPrivileges(dataDir string, log *slog.Logger) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(dataDir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s", dataDir)
	}
	uid, gid, takeOwnership := runAs(int(stat.Uid), int(stat.Gid))
	if takeOwnership {
		// The directory and the database files directly in it; nothing is followed.
		paths := []string{dataDir}
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Type().IsRegular() {
				paths = append(paths, filepath.Join(dataDir, e.Name()))
			}
		}
		for _, p := range paths {
			if err := os.Lchown(p, uid, gid); err != nil {
				return fmt.Errorf("take ownership of %s: %w", p, err)
			}
		}
		log.Info("data directory was owned by root; it now belongs to the server's user", "dir", dataDir, "uid", uid)
	}
	// Order matters: supplementary groups and the group must go while still root.
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("drop supplementary groups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("switch to group %d: %w", gid, err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("switch to user %d: %w", uid, err)
	}
	if os.Geteuid() == 0 || os.Getuid() == 0 {
		return fmt.Errorf("still running as root after switching to user %d", uid)
	}
	log.Info("running without root privileges", "uid", uid, "gid", gid)
	return nil
}

// checkWritable reports, in terms the person deploying can act on, when the data
// directory cannot be written. SQLite's own error for this says only that it was
// "unable to open database file".
func checkWritable(dataDir string) error {
	f, err := os.CreateTemp(dataDir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("data directory %s is not writable by this process (user %d, group %d): %v. "+
			"Make the directory writable by that user (for example: chown %d:%d <directory on the host>), "+
			"or start the container as the directory's owner with --user <uid>:<gid>",
			dataDir, os.Geteuid(), os.Getegid(), err, os.Geteuid(), os.Getegid())
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}
