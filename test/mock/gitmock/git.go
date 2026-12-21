package gitmock

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

type Impl struct{}

func New() *Impl {
	return &Impl{}
}

func (c *Impl) SetupFilesystem() error {
	panic("implement me")
}

func (c *Impl) RemoteReferences(_ context.Context, _ string) ([]*plumbing.Reference, error) {
	panic("implement me")
}

func (c *Impl) CloneCommit(_ context.Context, _ string, _ string) (*git.Repository, error) {
	panic("implement me")
}

func (c *Impl) copyToMemory(origin billy.Filesystem) (billy.Filesystem, error) {
	newFs := memfs.New()
	if err := copyRecursively(origin, newFs, ""); err != nil {
		return nil, err
	}
	return newFs, nil
}

// copyRecursively mirrors the directory tree of origin into memory, creating
// subdirectories with os.ModePerm and copying every file along the way.
func copyRecursively(origin, memory billy.Filesystem, currentPath string) error {
	files, err := origin.ReadDir(currentPath)
	if err != nil {
		return err
	}

	for _, file := range files {
		fileName := filepath.Join(currentPath, file.Name())
		if file.IsDir() {
			if err := memory.MkdirAll(fileName, os.ModePerm); err != nil {
				return err
			}
			if err := copyRecursively(origin, memory, fileName); err != nil {
				return err
			}
			continue
		}
		if err := copyMemoryFile(origin, memory, fileName); err != nil {
			return err
		}
	}
	return nil
}

// copyMemoryFile copies a single file from the origin filesystem into memory.
func copyMemoryFile(origin, memory billy.Filesystem, fileName string) error {
	src, err := origin.Open(fileName)
	if err != nil {
		return err
	}

	dst, err := memory.Create(fileName)
	if err != nil {
		return err
	}

	if _, err = io.Copy(dst, src); err != nil {
		return err
	}
	if err = dst.Close(); err != nil {
		return err
	}
	return src.Close()
}
