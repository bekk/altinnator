package altinnmock_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const texasImage = "ghcr.io/nais/texas:2026-11-05-083041-a994632@sha256:f2476eba671fc289a1268feef5c5a1fbe6fc0a266ec9f990038d059aa90ce678"

// Texas signs its grants with the client's private key, given as a JWK. The mock does not check the signature, so any
// key will do
func clientKey() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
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
	Expect(err).NotTo(HaveOccurred())
	return string(jwk)
}

func startTexas(ctx SpecContext) string {
	mockURL, err := url.Parse(server.URL)
	Expect(err).NotTo(HaveOccurred())
	port, err := strconv.Atoi(mockURL.Port())
	Expect(err).NotTo(HaveOccurred())
	mockInContainer := "http://" + testcontainers.HostInternal + ":" + mockURL.Port()

	texas, err := testcontainers.Run(ctx, texasImage,
		testcontainers.WithHostPortAccess(port),
		testcontainers.WithExposedPorts("3000/tcp"),
		testcontainers.WithEnv(map[string]string{
			"BIND_ADDRESS":                "0.0.0.0:3000",
			"MASKINPORTEN_ENABLED":        "true",
			"MASKINPORTEN_CLIENT_ID":      "dev-client",
			"MASKINPORTEN_CLIENT_JWK":     clientKey(),
			"MASKINPORTEN_WELL_KNOWN_URL": mockInContainer + "/.well-known/oauth-authorization-server",
		}),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("3000/tcp")),
	)
	DeferCleanup(func() { Expect(testcontainers.TerminateContainer(texas)).To(Succeed()) })
	Expect(err).NotTo(HaveOccurred())

	address, err := texas.PortEndpoint(ctx, "3000/tcp", "http")
	Expect(err).NotTo(HaveOccurred())
	return address
}

var _ = Describe("Texas against the mock's Maskinporten", func() {
	It("gets a token that Altinn's exchange accepts", func(ctx SpecContext) {
		texas := startTexas(ctx)

		answer, err := http.Post(texas+"/api/v1/token", "application/x-www-form-urlencoded", strings.NewReader(
			url.Values{"identity_provider": {"maskinporten"}, "target": {writeScope}}.Encode()))
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = answer.Body.Close() }()
		var body map[string]any
		Expect(json.NewDecoder(answer.Body).Decode(&body)).To(Succeed())
		Expect(answer.StatusCode).To(Equal(http.StatusOK), "%v", body)

		token := body["access_token"].(string)
		Expect(claimsOf(token)).To(HaveKeyWithValue("scope", writeScope))
		exchanged := exchange(map[string]string{"Authorization": "Bearer " + token})
		Expect(exchanged.status).To(Equal(http.StatusOK), exchanged.body)
	}, NodeTimeout(3*time.Minute))
})
