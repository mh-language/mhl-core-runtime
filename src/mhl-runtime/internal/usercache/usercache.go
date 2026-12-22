// Package usercache is where a run leaves records for the next run of the
// same user: the extension checks and manifests of
// internal/extension/external and the parsed programs of
// internal/lang/parser. A record is trusted only when this user owns it and
// no one else can write it, and it is written atomically, readable by this
// user only. What a record means, and when it stands for what it recorded,
// is each caller's own.
package usercache

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Dir resolves the record directory the environment variable env names:
// unset, <user cache dir>/mhl/<sub>; empty or "off", none (false); anything
// else, that path made absolute. There is none either where Trusted trusts
// nothing (Windows), so that no run writes a record no run could read.
func Dir(env, sub string) (string, bool) {
	if !ownersKnown {
		return "", false
	}
	if v, set := os.LookupEnv(env); set {
		if v == "" || v == "off" {
			return "", false
		}
		abs, err := filepath.Abs(v)
		return abs, err == nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(base, "mhl", sub), true
}

// Trusted reports whether info, from os.Lstat, is a regular file this
// process's user owns and neither its group nor others can write. Elsewhere
// than Linux and macOS nothing is trusted, so no record is ever read there.
func Trusted(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && ownedByUser(info) && info.Mode().Perm()&0o022 == 0
}

// tempPrefix starts the name of a record still being written.
const tempPrefix = ".record-"

// Write replaces the file at path, inside dir, with what write writes:
// through a temporary file renamed over it, so a reader sees the old record
// or the new one and never a part. The file is readable and writable by this
// user only; dir, when missing, is made so too. write is called only once
// the temporary file exists: a directory no record can be written to costs
// no encoding.
func Write(dir, path string, write func(io.Writer) error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	if err := write(tmp); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Prune removes, among the first scan entries of dir (all of them when scan
// is 0 or less), the temporary files a crashed Write left over an hour ago,
// and every record — a regular *.json file other than keep — that gone
// says stands for nothing any more. It is meant to run after a Write, which
// is after the full work a record saves.
func Prune(dir, keep string, scan int, gone func(path string, e fs.DirEntry) bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for i, e := range entries {
		if scan > 0 && i == scan {
			return
		}
		path := filepath.Join(dir, e.Name())
		if path == keep || !e.Type().IsRegular() {
			continue
		}
		if strings.HasPrefix(e.Name(), tempPrefix) {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(path)
			}
			continue
		}
		if strings.HasSuffix(e.Name(), ".json") && gone(path, e) {
			_ = os.Remove(path)
		}
	}
}
