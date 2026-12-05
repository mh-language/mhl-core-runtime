package external

import (
	"os"
	"path/filepath"
)

// BundledDirEnv overrides where the bundled extensions are looked up: the
// directory holding their BundleLockName and one <id>/ per extension. Set but
// empty, it turns bundled extensions off (a hermetic test, a deployment that
// wants only what its project locked).
const BundledDirEnv = "MHL_BUNDLED_EXTENSIONS"

// BundleLockName is the lock at the root of a bundled-extensions directory.
// It has the project lock's format and is checked the same way (executable
// and package sha256), so a corrupted or tampered bundle is reported, not
// run. It is written by `mhl extension bundle`, never by hand.
const BundleLockName = "extensions.lock"

// BundledDir returns the directory of the extensions shipped with this
// runtime, and whether there is one. Unless BundledDirEnv says otherwise it
// is the first of these, relative to the running executable (symlinks
// resolved), that holds a BundleLockName:
//
//	<exe dir>/extensions            release archive, studio sidecar, VS Code bin/
//	<exe dir>/../lib/mhl/extensions an FHS-style install (bin/mhl + lib/mhl/)
func BundledDir() (string, bool) {
	if dir, set := os.LookupEnv(BundledDirEnv); set {
		if dir == "" {
			return "", false
		}
		return dir, hasBundleLock(dir)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	for _, dir := range bundledCandidates(exe) {
		if hasBundleLock(dir) {
			return dir, true
		}
	}
	return "", false
}

// bundledCandidates lists, in order, where a bundle may sit relative to exe.
func bundledCandidates(exe string) []string {
	bin := filepath.Dir(exe)
	return []string{
		filepath.Join(bin, "extensions"),
		filepath.Join(bin, "..", "lib", "mhl", "extensions"),
	}
}

func hasBundleLock(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, BundleLockName))
	return err == nil && info.Mode().IsRegular()
}
