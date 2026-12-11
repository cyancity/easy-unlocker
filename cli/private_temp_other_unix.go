//go:build !windows && !linux && !darwin

package cli

func platformPrivateTempRoot() (string, error) {
	return "/tmp", nil
}
