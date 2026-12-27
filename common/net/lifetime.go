package net

import (
	"context"
	"sync"
)

// CloseWithLifetime closes once on either an explicit close or owner cancellation.
// Explicit close also detaches the callback so the owner need not retain the resource.
func CloseWithLifetime(owner context.Context, closeResource func() error) func() error {
	closeOnce := sync.OnceValue(closeResource)
	stop := context.AfterFunc(owner, func() { _ = closeOnce() })
	return func() error {
		stop()
		return closeOnce()
	}
}
