package output

import (
	"fmt"
	"os"
)

// The mixer socket's name counts for the whole machine: with one name, two
// test runs at the same time would keep each other from starting.
func init() { mixerSocket = fmt.Sprintf("@/tmp/mixer-service-test-%d", os.Getpid()) }
