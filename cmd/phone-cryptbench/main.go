// phone-cryptbench checks inline encryption and measures fscrypt (package cryptbench, 43-phone-partitions.md §11.7, §11.8): a program of its own, in the development image only (phone-fw-cryptbench), never in kario-system.
package main

import (
	"os"

	"github.com/kario-os/kario/cryptbench"
)

func main() { os.Exit(cryptbench.Main(os.Args[1:], os.Stdout, os.Stderr)) }
