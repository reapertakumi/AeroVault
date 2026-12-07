//go:build !linux && !darwin && !freebsd

package web

import "io/fs"

func addedTime(fi fs.FileInfo) int64 { return fi.ModTime().Unix() }
