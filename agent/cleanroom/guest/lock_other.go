//go:build !unix

package guest

import "os"

// lockState prepares the state folder. The launcher runs only in the Linux
// virtual machine; other systems build it for tests without a lock.
func lockState(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return func() {}, nil
}
