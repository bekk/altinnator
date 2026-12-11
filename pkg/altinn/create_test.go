package altinn_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Client.CreateMaskinportenSchema", func() {
	var (
		status        int
		answer        string
		requests      []writeRequest
		tokenProvider *fakeTokenProvider
		server        *httptest.Server
		client        *altinn.Client
		content       altinn.MaskinportenSchemaContent
	)

	BeforeEach(func() {
		status = http.StatusCreated
		answer = ""
		requests = nil
		tokenProvider = &fakeTokenProvider{}
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			requests = append(requests, writeRequest{
				method:        r.Method,
				path:          r.URL.Path,
				authorization: r.Header.Get("Authorization"),
				contentType:   r.Header.Get("Content-Type"),
				body:          string(body),
			})
			w.WriteHeader(status)
			_, _ = w.Write([]byte(answer))
		}))
		DeferCleanup(server.Close)
		client = altinn.NewClient(server.URL, server.Client(), "123456789", "acme", tokenProvider)
		content = altinn.MaskinportenSchemaContent{
			Scopes:                []string{"acme:example:read"},
			Title:                 altinn.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
			Description:           altinn.MultilingualText{En: "The example", Nb: "Eksempelet", Nn: "Eksempelet"},
			DelegationDescription: altinn.MultilingualText{En: "Allows", Nb: "Gir", Nn: "Gir"},
			Homepage:              "https://example.com/api",
			ContactPoints:         []altinn.ContactPoint{{Category: "Kundesenter", Email: "post@example.com"}},
			Keywords:              []altinn.Keyword{{Word: "eksempel", Language: "nb"}},
		}
	})

	It("posts the resource, owned by the organisation, with a token", func() {
		err := client.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

		Expect(err).NotTo(HaveOccurred())
		Expect(requests).To(HaveLen(1))
		Expect(requests[0].method).To(Equal(http.MethodPost))
		Expect(requests[0].path).To(Equal("/resourceregistry/api/v1/resource"))
		Expect(requests[0].authorization).To(Equal("Bearer test-token"))
		Expect(requests[0].contentType).To(Equal("application/json"))
		Expect(requests[0].body).To(MatchJSON(`{
			"identifier": "acme-example-api",
			"title": {"en": "Example API", "nb": "Eksempel-API", "nn": "Eksempel-API"},
			"description": {"en": "The example", "nb": "Eksempelet", "nn": "Eksempelet"},
			"rightDescription": {"en": "Allows", "nb": "Gir", "nn": "Gir"},
			"homepage": "https://example.com/api",
			"contactPoints": [{"category": "Kundesenter", "email": "post@example.com", "telephone": "", "contactPage": ""}],
			"keywords": [{"word": "eksempel", "language": "nb"}],
			"resourceReferences": [
				{"referenceSource": "Default", "reference": "acme:example:read", "referenceType": "MaskinportenScope"}
			],
			"delegable": true,
			"visible": true,
			"resourceType": "MaskinportenSchema",
			"hasCompetentAuthority": {"organization": "123456789", "orgcode": "acme"},
			"accessListMode": "Disabled"
		}`))
	})

	It("leaves out the homepage and keywords when they are empty, but sends an empty list of contact points", func() {
		content.Homepage, content.ContactPoints, content.Keywords = "", nil, nil

		err := client.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

		Expect(err).NotTo(HaveOccurred())
		Expect(requests[0].body).NotTo(ContainSubstring("homepage"))
		Expect(requests[0].body).To(ContainSubstring(`"contactPoints":[]`))
		Expect(requests[0].body).NotTo(ContainSubstring("keywords"))
	})

	It("fails with ErrTaken when Altinn has a resource with the id", func() {
		status = http.StatusConflict

		err := client.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

		Expect(err).To(MatchError(altinn.ErrTaken))
		Expect(tokenProvider.refused).To(BeEmpty())
	})

	DescribeTable("fails with ErrRejected and Altinn's reasons when Altinn will not take the resource",
		func(rejectedStatus int, reasons string) {
			status, answer = rejectedStatus, reasons

			err := client.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

			Expect(err).To(MatchError(altinn.ErrRejected))
			Expect(err).To(MatchError(ContainSubstring(reasons)))
			Expect(tokenProvider.refused).To(BeEmpty())
		},
		Entry("with 400", http.StatusBadRequest, `{"errors":{"Title":["Missing title in nn"]}}`),
		Entry("with 401 and InvalidPrefix, which is about the scopes and not the token",
			http.StatusUnauthorized, `{"errors":{"InvalidPrefix":["digdir:example"]}}`),
	)

	It("fails with ErrForbidden, keeping the token, when Altinn forbids the write", func() {
		status, answer = http.StatusForbidden, ""

		err := client.CreateMaskinportenSchema(context.Background(), "kv-matrikkel-brukernavn", content)

		Expect(err).To(MatchError(altinn.ErrForbidden))
		Expect(err).To(MatchError(ContainSubstring("responded 403")))
		Expect(tokenProvider.refused).To(BeEmpty())
	})

	It("tells the token provider when Altinn refuses the token", func() {
		status = http.StatusUnauthorized

		err := client.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

		Expect(err).To(MatchError(ContainSubstring("responded 401")))
		Expect(err).NotTo(MatchError(altinn.ErrRejected))
		Expect(tokenProvider.refused).To(Equal([]string{"test-token"}))
	})

	DescribeTable("fails with ErrRejected without calling Altinn",
		func(id, message string) {
			err := client.CreateMaskinportenSchema(context.Background(), id, content)

			Expect(err).To(MatchError(altinn.ErrRejected))
			Expect(err).To(MatchError(ContainSubstring(message)))
			Expect(requests).To(BeEmpty())
		},
		Entry("when the id is one of Altinn's routes", "search", `"search" is one of Altinn's routes`),
		Entry("when the id breaks Altinn's rule", "ACME.API", `but was "ACME.API"`),
	)

	It("fails without calling Altinn when the client has no token provider", func() {
		readOnly := altinn.NewClient(server.URL, server.Client(), "123456789", "acme", nil)

		err := readOnly.CreateMaskinportenSchema(context.Background(), "acme-example-api", content)

		Expect(err).To(MatchError(ContainSubstring("needs an AccessTokenProvider")))
		Expect(requests).To(BeEmpty())
	})
})
