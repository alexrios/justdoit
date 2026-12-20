//go:build !unix

package main

import "os/exec"

func configureJobCmd(cmd *exec.Cmd) {}
