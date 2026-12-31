// Package filelock is the kernel's exclusive lock on an open file. It belongs to
// the open file, so it ends when its holder does, however that is, and leaves
// nothing a later command must judge stale. Never remove a lock file: a waiter
// would hold one nothing else can reach.
package filelock
