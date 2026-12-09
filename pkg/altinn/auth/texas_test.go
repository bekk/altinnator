package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/kartverket/altinnator/internal/altinnmock"
	"github.com/kartverket/altinnator/internal/texastest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Provider with Texas and the Altinn mock", func() {
	It("gets an Altinn token that lets Altinnator write the organisation's resources", func(ctx SpecContext) {
		mock := altinnmock.New()
		altinn := httptest.NewServer(mock)
		DeferCleanup(altinn.Close)
		texas, stop, err := texastest.Start(ctx, altinn.URL)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(stop)
		provider := NewProvider(Config{TexasTokenURL: texas + "/api/v1/token", PlatformBaseURL: altinn.URL},
			&http.Client{Timeout: 10 * time.Second})

		token, err := provider.Token(ctx)
		Expect(err).NotTo(HaveOccurred())

		texts := map[string]string{"en": "Test", "nb": "Test", "nn": "Test"}
		body, err := json.Marshal(map[string]any{
			"identifier":            "acme-texas-test",
			"title":                 texts,
			"description":           texts,
			"rightDescription":      texts,
			"contactPoints":         []any{},
			"resourceType":          "MaskinportenSchema",
			"hasCompetentAuthority": map[string]string{"organization": "123456789", "orgcode": "acme"},
			"resourceReferences": []any{map[string]string{
				"referenceSource": "Default", "reference": "acme:test", "referenceType": "MaskinportenScope",
			}},
		})
		Expect(err).NotTo(HaveOccurred())
		request, err := http.NewRequestWithContext(ctx, http.MethodPost,
			altinn.URL+"/resourceregistry/api/v1/resource", bytes.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		request.Header.Set("Authorization", "Bearer "+token.Reveal())
		request.Header.Set("Content-Type", "application/json")
		answer, err := http.DefaultClient.Do(request)
		Expect(err).NotTo(HaveOccurred())
		_ = answer.Body.Close()

		Expect(answer.StatusCode).To(Equal(http.StatusCreated))
		_, created := mock.Resource("acme-texas-test")
		Expect(created).To(BeTrue())
	}, NodeTimeout(3*time.Minute))
})
