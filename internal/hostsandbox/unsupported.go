//go:build !linux

package hostsandbox

import "errors"

func open(Config) (*Sandbox, error) {
	return nil, errors.New("host_sandbox is supported only on Linux so far; turn host_sandbox off on this machine")
}

func (s *Sandbox) argv(Job, string) ([]string, error) {
	return nil, errors.New("host sandbox is not available on this platform")
}

func (s *Sandbox) launchStep() ([]string, error) {
	return nil, errors.New("host sandbox is not available on this platform")
}

func (c *Cmd) startSandbox() error {
	return errors.New("host sandbox is not available on this platform")
}

func (c *Cmd) endFirst() {}
