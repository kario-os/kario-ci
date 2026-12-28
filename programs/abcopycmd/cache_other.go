//go:build !linux

package abcopycmd

import "os"

func dropCache(*os.File) {}
