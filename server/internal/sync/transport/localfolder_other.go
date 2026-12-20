//go:build !unix

package transport

// openNonblock is 0 where opening a path in the folder cannot wait for a
// writer (Windows) or O_NONBLOCK does not exist; the type check after open
// still applies.
const openNonblock = 0
