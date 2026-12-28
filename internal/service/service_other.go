//go:build !darwin && !windows

package service

import "errors"

func Supported() bool      { return false }
func IsLoaded(string) bool { return false }

func Start(string, string) error { return errors.New("LaunchAgent requires macOS") }
func Stop(string) error          { return errors.New("LaunchAgent requires macOS") }
