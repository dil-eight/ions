//go:build !unix

package runner

// openNoWait is 0 where there are no named pipes in folders.
const openNoWait = 0
