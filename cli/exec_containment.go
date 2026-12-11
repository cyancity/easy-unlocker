package cli

import "os"

type processContainment interface {
	forward(os.Signal)
	kill()
	close()
}
