//go:build !unix

package offsite

func lock(string) (func(), bool) { return func() {}, true }
