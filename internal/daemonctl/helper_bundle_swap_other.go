//go:build !darwin && !ios && !android

package daemonctl

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

func copyHelperBundleDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func swapHelperBundleDirs(a, b string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(b), ".kong-server-swap-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	parked := filepath.Join(tmp, filepath.Base(b))
	if err := os.Rename(b, parked); err != nil {
		return err
	}
	if err := os.Rename(a, b); err != nil {
		_ = os.Rename(parked, b)
		return err
	}
	if err := os.Rename(parked, a); err != nil {
		return err
	}
	return nil
}

func refreshHelperBundleRegistration(context.Context, string) {}
