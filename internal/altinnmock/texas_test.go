package altinnmock_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kartverket/altinnator/internal/texastest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Texas against the mock's Maskinporten", func() {
	It("gets a token that Altinn's exchange accepts", func(ctx SpecContext) {
		texas, stop, err := texastest.Start(ctx, server.URL)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(stop)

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
