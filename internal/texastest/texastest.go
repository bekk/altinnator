// Package texastest runs Texas (https://github.com/nais/texas) in Docker for tests, with the Altinn mock playing
// Maskinporten.
package texastest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"
	"strconv"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const image = "ghcr.io/nais/texas:2026-11-05-083041-a994632@sha256:f2476eba671fc289a1268feef5c5a1fbe6fc0a266ec9f990038d059aa90ce678"

// Start runs Texas against the Altinn mock at mockURL, which must listen on the host, and returns Texas's base URL and a
// function that stops it.
func Start(ctx context.Context, mockURL string) (string, func() error, error) {
	mock, err := url.Parse(mockURL)
	if err != nil {
		return "", nil, err
	}
	port, err := strconv.Atoi(mock.Port())
	if err != nil {
		return "", nil, err
	}
	key, err := clientKey()
	if err != nil {
		return "", nil, err
	}
	mockInContainer := "http://" + testcontainers.HostInternal + ":" + mock.Port()

	texas, err := testcontainers.Run(ctx, image,
		testcontainers.WithHostPortAccess(port),
		testcontainers.WithExposedPorts("3000/tcp"),
		testcontainers.WithEnv(map[string]string{
			"BIND_ADDRESS":                "0.0.0.0:3000",
			"MASKINPORTEN_ENABLED":        "true",
			"MASKINPORTEN_CLIENT_ID":      "dev-client",
			"MASKINPORTEN_CLIENT_JWK":     key,
			"MASKINPORTEN_WELL_KNOWN_URL": mockInContainer + "/.well-known/oauth-authorization-server",
		}),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("3000/tcp")),
	)
	stop := func() error { return testcontainers.TerminateContainer(texas) }
	// Run can return a container that started but never got ready
	if err != nil {
		return "", nil, errors.Join(err, stop())
	}
	address, err := texas.PortEndpoint(ctx, "3000/tcp", "http")
	if err != nil {
		return "", nil, errors.Join(err, stop())
	}
	return address, stop, nil
}

// Texas signs its grants with the client's private key, given as a JWK. The mock does not check the signature, so any
// key will do
func clientKey() (string, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	key.Precompute()
	number := func(n *big.Int) string { return base64.RawURLEncoding.EncodeToString(n.Bytes()) }
	jwk, err := json.Marshal(map[string]string{
		"kty": "RSA",
		"alg": "RS256",
		"kid": "test",
		"n":   number(key.N),
		"e":   number(big.NewInt(int64(key.E))),
		"d":   number(key.D),
		"p":   number(key.Primes[0]),
		"q":   number(key.Primes[1]),
		"dp":  number(key.Precomputed.Dp),
		"dq":  number(key.Precomputed.Dq),
		"qi":  number(key.Precomputed.Qinv),
	})
	return string(jwk), err
}
