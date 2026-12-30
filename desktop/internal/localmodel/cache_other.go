//go:build (!darwin || ios) && (!linux || android)

package localmodel

import (
	"context"
	"os"
)

type cacheDirectory int

func openCache(string, bool) (cacheDirectory, error) { return -1, errCache }
func (cacheDirectory) close()                        {}
func (cacheDirectory) present(int64) bool            { return false }

type modelFile struct{ *os.File }

func (cacheDirectory) openModel(int64) (*modelFile, error) { return nil, errCache }
func (cacheDirectory) matches(string, *modelFile) bool     { return false }
func openImport(string, int64) (*os.File, error)           { return nil, errImport }

type stagedFile struct{ file *os.File }

func (cacheDirectory) stage() (*stagedFile, error)        { return nil, errCache }
func (*stagedFile) publish(context.Context, string) error { return errCache }
func (*stagedFile) discard()                              {}
