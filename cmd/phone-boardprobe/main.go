// phone-boardprobe is a board's bring-up probe (package boardprobe,
// 46-qcm6490-checklist.md §1.5): a program of its own, in the development
// image only (phone-fw-boardprobe), never in kario-system.
package main

import (
	"os"

	"github.com/kario-os/kario/boardprobe"
)

func main() { os.Exit(boardprobe.Main(os.Args[1:], os.Stdout, os.Stderr)) }
