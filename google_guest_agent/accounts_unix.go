// Copyright 2019 Google LLC

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at

//     https://www.apache.org/licenses/LICENSE-2.0

// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build !windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"syscall"

	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/cfg"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/run"
	"github.com/GoogleCloudPlatform/guest-logging-go/logger"
	"golang.org/x/sys/unix"
)

func getUIDAndGID(path string) (string, string) {
	if dir, err := os.Stat(path); err == nil {
		if stat, ok := dir.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("%d", stat.Uid), fmt.Sprintf("%d", stat.Gid)
		}
	}
	return "", ""
}

func createUser(ctx context.Context, username, uid, gid string) error {
	config := cfg.Get()
	useradd := config.Accounts.UserAddCmd
	if uid != "" {
		useradd = fmt.Sprintf("%s -u %s", useradd, uid)
	}
	if gid != "" {
		groupadd := config.Accounts.GroupAddCmd
		groupadd = fmt.Sprintf("%s -g %s", groupadd, gid)
		cmd, args := createUserGroupCmd(groupadd, "", username)
		if err := run.Quiet(ctx, cmd, args...); err != nil {
			return err
		}
		useradd = fmt.Sprintf("%s -g %s", useradd, gid)
	}
	cmd, args := createUserGroupCmd(useradd, username, "")
	return run.Quiet(ctx, cmd, args...)
}

func addUserToGroup(ctx context.Context, user, group string) error {
	config := cfg.Get()
	gpasswdadd := config.Accounts.GPasswdAddCmd
	cmd, args := createUserGroupCmd(gpasswdadd, user, group)
	return run.Quiet(ctx, cmd, args...)
}

func userExists(name string) (bool, error) {
	if _, err := user.Lookup(name); err != nil {
		return false, err
	}
	return true, nil
}

const maxAuthorizedKeysBytes = 10 << 20 // 10 MiB

// isAllowedAuthorizedKeysOwner reports whether an existing authorized_keys file
// with fileUID and fileMode may be read when reconciling keys for wantUID. It
// rejects negative wantUID and group- or world-writable files (matching OpenSSH
// StrictModes), and accepts files owned by wantUID as well as world-readable
// root-owned files (blocking non-public root files).
func isAllowedAuthorizedKeysOwner(fileUID, fileMode uint32, wantUID int) bool {
	if wantUID < 0 || fileMode&0o022 != 0 {
		return false
	}
	if int64(fileUID) == int64(wantUID) {
		return true
	}
	return fileUID == 0 && fileMode&0o004 != 0
}

func ignoringEINTR(fn func() error) error {
	for {
		err := fn()
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func closeFD(fd int, desc string) {
	if err := unix.Close(fd); err != nil {
		logger.Warningf("Failed to close %s: %v", desc, err)
	}
}

func openAt(dirFD int, name string, flags int, mode uint32) (int, error) {
	openFlags := flags | unix.O_CLOEXEC
	for {
		fd, err := unix.Openat(dirFD, name, openFlags, mode)
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
}

func openAtNoFollow(dirFD int, name string, flags int, mode uint32) (int, error) {
	return openAt(dirFD, name, flags|unix.O_NOFOLLOW, mode)
}

func isSymlinkAt(dirFD int, name string) bool {
	var st unix.Stat_t
	err := ignoringEINTR(func() error {
		return unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	})
	return err == nil && uint32(st.Mode)&uint32(unix.S_IFMT) == uint32(unix.S_IFLNK)
}

// openDirOrSymlink opens name relative to dirFD as a directory without
// following symlinks first. If name is a symlink, it reopens following the
// symlink (still with O_DIRECTORY so non-directories and FIFOs fail
// immediately) and reports followedSymlink=true so callers can require target
// UID ownership without allowing root-owned targets.
func openDirOrSymlink(dirFD int, name string) (fd int, followedSymlink bool, err error) {
	fd, err = openAtNoFollow(dirFD, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil && (errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) || errors.Is(err, unix.ENOTDIR)) && isSymlinkAt(dirFD, name) {
		fd, err = openAt(dirFD, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		return fd, true, err
	}
	return fd, false, err
}

func isEmptyDirFD(fd int) (bool, error) {
	dirFD, err := openAt(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return false, err
	}
	f := os.NewFile(uintptr(dirFD), ".ssh")
	defer func() {
		if err := f.Close(); err != nil {
			logger.Warningf("Failed to close .ssh directory handle: %v", err)
		}
	}()
	names, err := f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return len(names) == 0, nil
}

// checkTrustedDirStat validates HomeDir or .ssh opened with O_DIRECTORY. When
// enforceRoot is true, the directory must not be world-writable, must not be
// root-owned and group-writable by a non-root group, and must be owned by
// wantUID (or root when allowRootOwner is true).
func checkTrustedDirStat(st *unix.Stat_t, wantUID int, enforceRoot, allowRootOwner bool) error {
	if !enforceRoot {
		return nil
	}
	if uint32(st.Mode)&0o002 != 0 {
		return fmt.Errorf("directory is world-writable (mode %#o)", uint32(st.Mode)&0o777)
	}
	if st.Uid == 0 && st.Gid != 0 && uint32(st.Mode)&0o020 != 0 {
		return fmt.Errorf("root-owned directory with non-root gid %d is group-writable (mode %#o)", st.Gid, uint32(st.Mode)&0o777)
	}
	if allowRootOwner && st.Uid == 0 {
		return nil
	}
	if wantUID < 0 || int64(st.Uid) != int64(wantUID) {
		if allowRootOwner {
			return fmt.Errorf("directory has unexpected owner uid %d, want %d or 0", st.Uid, wantUID)
		}
		return fmt.Errorf("symlinked directory has unexpected owner uid %d, want %d", st.Uid, wantUID)
	}
	return nil
}

// openHomeDir opens homeDir (configured in root-managed /etc/passwd) and
// verifies ownership and permissions via checkTrustedDirStat. A symlinked
// homeDir is only accepted when the resolved directory is owned by uid itself.
// The caller must close the returned fd.
func openHomeDir(homeDir string, uid int, enforceRoot bool) (int, error) {
	if !filepath.IsAbs(homeDir) {
		return -1, fmt.Errorf("homedir %q must be an absolute path", homeDir)
	}
	cleanHome := filepath.Clean(homeDir)
	if cleanHome == "/" {
		return -1, fmt.Errorf("refusing %q as user homedir", homeDir)
	}
	homeFD, followedSymlink, err := openDirOrSymlink(unix.AT_FDCWD, cleanHome)
	if err != nil {
		return -1, fmt.Errorf("opening homedir %q: %w", homeDir, err)
	}
	var keepFD bool
	defer func() {
		if !keepFD {
			closeFD(homeFD, fmt.Sprintf("homedir %q", homeDir))
		}
	}()

	var st unix.Stat_t
	if err := ignoringEINTR(func() error { return unix.Fstat(homeFD, &st) }); err != nil {
		return -1, err
	}
	if err := checkTrustedDirStat(&st, uid, enforceRoot, !followedSymlink); err != nil {
		return -1, fmt.Errorf("homedir %q: %w", homeDir, err)
	}
	keepFD = true
	return homeFD, nil
}

// openOrCreateSSHDir opens ".ssh" inside homeFD, creating it with mode 0700
// and uid:gid ownership when createIfMissing is true. A symlinked ".ssh" is
// only accepted when the resolved directory is owned by uid itself. The caller
// must close the returned fd.
func openOrCreateSSHDir(homeFD, uid, gid int, createIfMissing, enforceRoot bool) (int, error) {
	fd, followedSymlink, err := openDirOrSymlink(homeFD, ".ssh")
	var keepFD, removeCreated bool
	defer func() {
		if !keepFD && fd >= 0 {
			closeFD(fd, ".ssh directory")
		}
		if removeCreated {
			if err := ignoringEINTR(func() error { return unix.Unlinkat(homeFD, ".ssh", unix.AT_REMOVEDIR) }); err != nil {
				logger.Warningf("Failed to remove temporary .ssh directory: %v", err)
			}
		}
	}()
	if err != nil {
		if followedSymlink || !errors.Is(err, unix.ENOENT) || !createIfMissing {
			return -1, fmt.Errorf("opening .ssh directory: %w", err)
		}
		if mkErr := ignoringEINTR(func() error { return unix.Mkdirat(homeFD, ".ssh", 0700) }); mkErr != nil {
			if !errors.Is(mkErr, unix.EEXIST) {
				return -1, fmt.Errorf("creating .ssh directory: %w", mkErr)
			}
			fd, followedSymlink, err = openDirOrSymlink(homeFD, ".ssh")
			if err != nil {
				return -1, fmt.Errorf("opening .ssh directory: %w", err)
			}
		} else {
			removeCreated = true
			fd, err = openAtNoFollow(homeFD, ".ssh", unix.O_RDONLY|unix.O_DIRECTORY, 0)
			if err != nil {
				return -1, fmt.Errorf("opening newly created .ssh directory: %w", err)
			}
			var createdSt unix.Stat_t
			if err := ignoringEINTR(func() error { return unix.Fstat(fd, &createdSt) }); err != nil {
				return -1, err
			}
			if createdSt.Uid != uint32(os.Geteuid()) {
				removeCreated = false
				return -1, fmt.Errorf(".ssh directory owner changed after creation (uid %d)", createdSt.Uid)
			}
			empty, err := isEmptyDirFD(fd)
			if err != nil {
				return -1, fmt.Errorf("verifying newly created .ssh directory is empty: %w", err)
			}
			if !empty {
				removeCreated = false
				return -1, fmt.Errorf("newly created .ssh directory is unexpectedly non-empty")
			}
			if uid >= 0 || gid >= 0 {
				if err := ignoringEINTR(func() error { return unix.Fchown(fd, uid, gid) }); err != nil {
					return -1, fmt.Errorf("setting ownership of .ssh directory: %w", err)
				}
			}
			removeCreated = false
			if err := ignoringEINTR(func() error { return unix.Fchmod(fd, 0700) }); err != nil {
				return -1, fmt.Errorf("setting permissions on .ssh directory: %w", err)
			}
		}
	}

	var st unix.Stat_t
	if err := ignoringEINTR(func() error { return unix.Fstat(fd, &st) }); err != nil {
		return -1, err
	}
	if err := checkTrustedDirStat(&st, uid, enforceRoot, !followedSymlink); err != nil {
		return -1, fmt.Errorf(".ssh directory: %w", err)
	}
	keepFD = true
	return fd, nil
}

// readAuthorizedKeysAt reads "authorized_keys" relative to sshFD without
// following symlinks or blocking on FIFOs, returning (nil, false, nil) if it
// does not exist. Ownership and permission checks are enforced when
// enforceOwner is true.
func readAuthorizedKeysAt(sshFD, uid int, enforceOwner bool) (contents []byte, exists bool, err error) {
	fd, err := openAtNoFollow(sshFD, "authorized_keys", unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("opening authorized_keys: %w", err)
	}
	var f *os.File
	defer func() {
		if f != nil {
			if err := f.Close(); err != nil {
				logger.Warningf("Failed to close authorized_keys: %v", err)
			}
			return
		}
		closeFD(fd, "authorized_keys")
	}()

	var st unix.Stat_t
	if err := ignoringEINTR(func() error { return unix.Fstat(fd, &st) }); err != nil {
		return nil, false, err
	}
	if uint32(st.Mode)&uint32(unix.S_IFMT) != uint32(unix.S_IFREG) {
		return nil, false, fmt.Errorf("authorized_keys is not a regular file (mode %#o)", uint32(st.Mode))
	}
	if uint64(st.Nlink) != 1 {
		return nil, false, fmt.Errorf("authorized_keys has %d hard links, want 1", uint64(st.Nlink))
	}
	if enforceOwner && !isAllowedAuthorizedKeysOwner(st.Uid, uint32(st.Mode), uid) {
		return nil, false, fmt.Errorf("authorized_keys has disallowed owner uid %d or mode %#o for user uid %d", st.Uid, uint32(st.Mode)&0o777, uid)
	}
	if st.Size > maxAuthorizedKeysBytes {
		return nil, false, fmt.Errorf("authorized_keys exceeds max size (%d > %d)", st.Size, maxAuthorizedKeysBytes)
	}

	if err := ignoringEINTR(func() error { return unix.SetNonblock(fd, false) }); err != nil {
		logger.Warningf("Failed to clear O_NONBLOCK on authorized_keys: %v", err)
	}
	f = os.NewFile(uintptr(fd), "authorized_keys")

	data, err := io.ReadAll(io.LimitReader(f, maxAuthorizedKeysBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxAuthorizedKeysBytes {
		return nil, false, fmt.Errorf("authorized_keys exceeds max size (%d bytes)", maxAuthorizedKeysBytes)
	}
	return data, true, nil
}

// writeAuthorizedKeysAt writes content to a unique O_EXCL temporary file inside
// sshFD, sets ownership and 0600 permissions on the open handle, syncs, and
// atomically renames it over "authorized_keys".
func writeAuthorizedKeysAt(sshFD int, content []byte, uid, gid int) error {
	tmpName := ".authorized_keys.google." + rand.Text()

	tmpFD, err := openAtNoFollow(sshFD, tmpName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("creating temporary authorized_keys: %w", err)
	}
	tmpFile := os.NewFile(uintptr(tmpFD), tmpName)
	var closed, renamed bool
	defer func() {
		if !closed {
			if err := tmpFile.Close(); err != nil {
				logger.Warningf("Failed to close temporary file %q: %v", tmpName, err)
			}
		}
		if !renamed {
			if err := ignoringEINTR(func() error { return unix.Unlinkat(sshFD, tmpName, 0) }); err != nil {
				logger.Warningf("Failed to remove temporary file %q: %v", tmpName, err)
			}
		}
	}()

	if _, err := tmpFile.Write(content); err != nil {
		return fmt.Errorf("writing temporary authorized_keys: %w", err)
	}
	if uid >= 0 || gid >= 0 {
		if err := tmpFile.Chown(uid, gid); err != nil {
			return fmt.Errorf("setting ownership of new keys file: %w", err)
		}
	}
	if err := tmpFile.Chmod(0600); err != nil {
		return fmt.Errorf("setting permissions on new keys file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("syncing new keys file: %w", err)
	}
	closed = true
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("closing new keys file: %w", err)
	}
	if err := ignoringEINTR(func() error { return unix.Renameat(sshFD, tmpName, sshFD, "authorized_keys") }); err != nil {
		return fmt.Errorf("renaming temporary authorized_keys: %w", err)
	}
	renamed = true
	return nil
}

// writeAuthorizedKeysFile reconciles keys into passwd.HomeDir/.ssh/authorized_keys
// using directory-pinned descriptors, returning true when authorized_keys was
// written. Ownership and permission checks apply when running as root (euid == 0).
func writeAuthorizedKeysFile(passwd *passwdEntry, keys []string, gcomment string) (bool, error) {
	return writeAuthorizedKeysFileWithEnforce(passwd, keys, gcomment, os.Geteuid() == 0)
}

func writeAuthorizedKeysFileWithEnforce(passwd *passwdEntry, keys []string, gcomment string, enforceRoot bool) (bool, error) {
	homeFD, err := openHomeDir(passwd.HomeDir, passwd.UID, enforceRoot)
	if err != nil {
		return false, err
	}
	defer closeFD(homeFD, fmt.Sprintf("homedir %q", passwd.HomeDir))

	sshFD, err := openOrCreateSSHDir(homeFD, passwd.UID, passwd.GID, len(keys) > 0, enforceRoot)
	if err != nil {
		if len(keys) == 0 {
			if isSymlinkAt(homeFD, ".ssh") {
				if uerr := ignoringEINTR(func() error { return unix.Unlinkat(homeFD, ".ssh", 0) }); uerr != nil && !errors.Is(uerr, unix.ENOENT) {
					return false, fmt.Errorf("removing symlinked .ssh directory: %w", uerr)
				}
				return false, nil
			}
			if errors.Is(err, unix.ENOENT) {
				return false, nil
			}
		}
		return false, err
	}
	defer closeFD(sshFD, ".ssh directory")

	akContents, exists, err := readAuthorizedKeysAt(sshFD, passwd.UID, enforceRoot)
	if err != nil {
		if len(keys) == 0 {
			if uerr := ignoringEINTR(func() error { return unix.Unlinkat(sshFD, "authorized_keys", 0) }); uerr != nil && !errors.Is(uerr, unix.ENOENT) {
				return false, fmt.Errorf("removing unreadable authorized_keys: %w", uerr)
			}
			return false, nil
		}
		return false, err
	}
	if !exists && len(keys) == 0 {
		return false, nil
	}

	userKeys := parseUserKeys(akContents, gcomment)
	var buf bytes.Buffer
	for _, key := range userKeys {
		fmt.Fprintf(&buf, "%s\n", key)
	}
	for _, key := range keys {
		fmt.Fprintf(&buf, "%s\n%s\n", gcomment, key)
	}

	if err := writeAuthorizedKeysAt(sshFD, buf.Bytes(), passwd.UID, passwd.GID); err != nil {
		return false, err
	}
	return true, nil
}
