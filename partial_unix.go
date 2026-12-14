//go:build darwin || linux

package portus

import (
	"errors"
	"os"
	"syscall"
)

// The lock belongs to the descriptor and drops automatically after a crash.
func lockPartial(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	locked := false
	defer func() {
		if !locked {
			f.Close()
		}
	}()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	entry, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, entry) || info.Mode() != 0600 || st.Nlink != 1 || int(st.Uid) != os.Geteuid() {
		return nil, errors.New("portus: unsafe partial file")
	}
	locked = true
	return f, nil
}
