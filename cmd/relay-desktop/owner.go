package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"personal-relay/internal/desktop/profile"
)

// The OS lock is authoritative; no PID/port registry is trusted. Reopen uses
// only owner-private files, so secrets never go to a stale/unverified listener.
// The lock inode is deliberately never unlinked (including on clean shutdown).
type desktopOwner struct {
	dir  string
	lock *os.File
}

func acquireOwner(root string) (*desktopOwner, error) {
	dir := filepath.Join(root, ".desktop-owner")
	if e := profile.PrivateDirectory(dir); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, "lock")
	f, e := openOwnerFile(path)
	if e != nil {
		return nil, e
	}
	st, e := os.Lstat(path)
	actual, statErr := f.Stat()
	if e != nil || statErr != nil || !st.Mode().IsRegular() || !os.SameFile(st, actual) {
		f.Close()
		return nil, errors.New("unsafe desktop lock")
	}

	locked, e := tryOwnerLock(f)
	if e != nil {
		f.Close()
		return nil, e
	}
	o := &desktopOwner{dir: dir}
	if locked {
		o.lock = f
	} else {
		f.Close()
	}
	return o, nil
}
func (o *desktopOwner) primary() bool { return o.lock != nil }
func (o *desktopOwner) Close() {
	if o.lock != nil {
		o.lock.Close()
		o.lock = nil
	}
}
func ipcID() (string, error) {
	var b [16]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}
func validRequestName(name string) bool {
	if !strings.HasPrefix(name, "request-") || len(name) != 40 {
		return false
	}
	_, e := hex.DecodeString(name[8:])
	return e == nil
}

type reopenRequest struct {
	Path string `json:"path"`
}
type reopenResponse struct {
	OK bool `json:"ok"`
}

func privateJSON(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	id, e := ipcID()
	if e != nil {
		return e
	}
	tmp := path + "." + id
	f, e := createPrivate(tmp)
	if e != nil {
		return e
	}
	defer os.Remove(tmp)
	_, e = f.Write(b)
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
func readPrivateJSON(path string, v any) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() > 8192 {
		return errors.New("invalid IPC file")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 8193))
	d.DisallowUnknownFields()
	if e = d.Decode(v); e != nil {
		return e
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("invalid IPC data")
	}
	return nil
}
func (o *desktopOwner) reopen(ctx context.Context, path string) error {
	id, e := ipcID()
	if e != nil {
		return e
	}
	request := filepath.Join(o.dir, "request-"+id)
	response := filepath.Join(o.dir, "response-"+id)
	defer os.Remove(request)
	defer os.Remove(response)
	if e = privateJSON(request, reopenRequest{Path: path}); e != nil {
		return e
	}
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		var r reopenResponse
		if e = readPrivateJSON(response, &r); e == nil {
			if !r.OK {
				return errors.New("could not create reopen window")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("existing Relay did not answer; launch again if it stopped")
		case <-tick.C:
		}
	}
}
func (o *desktopOwner) serve(ctx context.Context, open func(string) error) {
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			o.poll(open)
		}
	}
}
func (o *desktopOwner) poll(open func(string) error) {
	entries, e := os.ReadDir(o.dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !validRequestName(name) {
			continue
		}
		request := filepath.Join(o.dir, name)
		st, e := os.Lstat(request)
		if e != nil {
			continue
		}
		if time.Since(st.ModTime()) > 2*time.Minute {
			os.Remove(request)
			continue
		}
		var r reopenRequest
		if readPrivateJSON(request, &r) != nil {
			continue
		}
		ok := filepath.IsAbs(r.Path) && len(r.Path) <= 4096 && open(r.Path) == nil
		_ = privateJSON(filepath.Join(o.dir, "response-"+name[8:]), reopenResponse{OK: ok})
		_ = os.Remove(request)
	}
}
