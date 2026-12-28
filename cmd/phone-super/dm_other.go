//go:build !linux

package main

import "errors"

// deviceMapper is Linux's; elsewhere there is none.
type deviceMapper struct{}

var errNoMapper = errors.New("no device mapper: Linux only")

func (deviceMapper) table(string) ([]target, error) { return nil, errNoMapper }

func (deviceMapper) reload(string, []target) error { return errNoMapper }
