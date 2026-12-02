package auth

import (
	"context"
	"time"
)

type tokenCache struct {
	lock    chan struct{}
	token   *Token
	now     func() time.Time
	leeway  time.Duration
	timeout time.Duration
}

func newTokenCache(now func() time.Time, leeway, timeout time.Duration) *tokenCache {
	return &tokenCache{lock: make(chan struct{}, 1), now: now, leeway: leeway, timeout: timeout}
}

func (c *tokenCache) get(ctx context.Context, fetch func(context.Context) (Token, error)) (Token, error) {
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		return Token{}, ctx.Err()
	}
	defer func() { <-c.lock }()
	if c.token != nil && !c.token.expired(c.now(), c.leeway) {
		return *c.token, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	token, err := fetch(ctx)
	if err != nil {
		return Token{}, err
	}
	c.token = &token
	return token, nil
}

func (c *tokenCache) clear(value string) {
	c.lock <- struct{}{}
	defer func() { <-c.lock }()
	if c.token != nil && c.token.value == value {
		c.token = nil
	}
}
