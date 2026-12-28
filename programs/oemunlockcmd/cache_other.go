//go:build !linux

package oemunlockcmd

import "os"

func dropCache(*os.File) {}
