//go:build windows

package ssh

// lockFile guards the shared connection, which Windows does not have.
func lockFile(string) (unlock func(), err error) { return func() {}, nil }
