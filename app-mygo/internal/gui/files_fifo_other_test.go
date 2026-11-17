//go:build windows

package gui

import "errors"

func mkfifo(path string) error { return errors.New("no fifo on windows") }
