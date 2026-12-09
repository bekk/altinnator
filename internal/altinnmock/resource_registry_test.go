package altinnmock_test

import (
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Reading a resource", func() {
	It("finds a resource by its id, with its version and timestamps", func() {
		Expect(mock.SetResource(resource("acme-test"))).To(Succeed())

		stored := fetch("acme-test")

		Expect(stored["identifier"]).To(Equal("acme-test"))
		Expect(stored["versionId"]).To(BeNumerically(">", 0))
		Expect(stored["createdAt"]).To(MatchRegexp(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}\+00:00$`))
		Expect(stored["createdAt"]).To(Equal(stored["updatedAt"]))
	})

	It("answers an unknown id with a 404 ProblemDetails, sent as application/json", func() {
		answer := get(resourcePath + "/acme-nothing")

		Expect(answer.status).To(Equal(http.StatusNotFound))
		Expect(answer.mediaType()).To(Equal("application/json"))
		Expect(answer.json()).To(HaveKeyWithValue("title", "Not Found"))
	})

	It("matches the id exactly, case included", func() {
		Expect(mock.SetResource(resource("acme-case"))).To(Succeed())

		Expect(get(resourcePath + "/ACME-CASE").status).To(Equal(http.StatusNotFound))
	})
})

var _ = Describe("Creating a resource", func() {
	It("answers 201 with a Location and no body, and the resource can then be read", func() {
		answer := create(resource("acme-test"))

		Expect(answer.status).To(Equal(http.StatusCreated))
		Expect(answer.header.Get("Location")).To(Equal(resourcePath + "/acme-test"))
		Expect(answer.body).To(BeEmpty())
		Expect(fetch("acme-test")["title"]).To(HaveKeyWithValue("nb", "acme-test nb"))
	})

	It("sets the version and timestamps itself, counting versions across resources", func() {
		body := resource("acme-first")
		body["versionId"] = 1000
		body["createdAt"] = "2000-01-01T00:00:00+00:00"
		create(body)
		create(resource("acme-second"))

		first, second := fetch("acme-first"), fetch("acme-second")

		Expect(second["versionId"]).To(Equal(first["versionId"].(float64) + 1))
		Expect(first["createdAt"]).To(Equal(first["updatedAt"]))
		Expect(first["createdAt"]).NotTo(HavePrefix("2000"))
	})

	It("keeps only Altinn's fields, drops nulls and fills in the defaults Altinn has", func() {
		body := resource("acme-test")
		body["somethingElse"] = "x"
		body["homepage"] = nil
		create(body)

		stored := fetch("acme-test")

		Expect(stored).NotTo(HaveKey("somethingElse"))
		Expect(stored).NotTo(HaveKey("homepage"))
		Expect(stored).To(HaveKeyWithValue("delegable", true))
		Expect(stored).To(HaveKeyWithValue("visible", true))
		Expect(stored).To(HaveKeyWithValue("accessListMode", "Disabled"))
	})

	It("refuses a body that is not a JSON object", func() {
		answer := writeJSON(http.MethodPost, resourcePath, []any{}, altinnToken(writeScope))

		Expect(answer.status).To(Equal(http.StatusBadRequest))
		Expect(answer.errors()).To(HaveKey("$"))
	})

	It("needs an Altinn token, and one with a scope to write", func() {
		noToken := send(http.MethodPost, resourcePath, strings.NewReader("{}"),
			map[string]string{"Content-Type": "application/json"})
		maskinporten := writeJSON(http.MethodPost, resourcePath, resource("acme-test"), maskinportenToken())
		readOnly := writeJSON(http.MethodPost, resourcePath, resource("acme-test"),
			altinnToken("altinn:resourceregistry/resource.read"))

		Expect(noToken.status).To(Equal(http.StatusUnauthorized))
		Expect(maskinporten.status).To(Equal(http.StatusUnauthorized))
		Expect(readOnly.status).To(Equal(http.StatusForbidden))
		Expect(readOnly.body).To(BeEmpty())
	})

	It("answers a body sent as something other than JSON with 415", func() {
		answer := send(http.MethodPost, resourcePath, strings.NewReader("{}"), map[string]string{
			"Authorization": "Bearer " + altinnToken(writeScope),
			"Content-Type":  "text/plain",
		})

		Expect(answer.status).To(Equal(http.StatusUnsupportedMediaType))
	})

	It("forbids another organisation's resource", func() {
		answer := create(resource("acme-test", ownedBy(otherOrg, otherOrgCode)))

		Expect(answer.status).To(Equal(http.StatusForbidden))
		Expect(answer.body).To(BeEmpty())
	})

	It("needs every scope to start with the organisation's prefix, unless the token has the admin scope", func() {
		answer := create(resource("acme-test", withScope("ldir:test")))
		asAdmin := writeJSON(http.MethodPost, resourcePath, resource("acme-test", withScope("ldir:test")),
			altinnToken(adminScope))

		Expect(answer.status).To(Equal(http.StatusUnauthorized))
		Expect(answer.errors()).To(Equal(map[string][]string{"InvalidPrefix": {"ldir:test"}}))
		Expect(answer.json()).To(HaveKeyWithValue("detail", "Not authorized for creating resource with the listed scopes"))
		Expect(asAdmin.status).To(Equal(http.StatusCreated))
	})

	It("answers an identifier that is taken with 409, as a JSON string", func() {
		create(resource("acme-test"))

		answer := create(resource("acme-test"))

		Expect(answer.status).To(Equal(http.StatusConflict))
		Expect(answer.body).To(Equal(`"The Resource already exist: acme-test"`))
	})
})

var _ = Describe("Updating a resource", func() {
	BeforeEach(func() {
		Expect(create(resource("acme-test")).status).To(Equal(http.StatusCreated))
	})

	It("adds a new version, keeps createdAt and answers 200 without a body", func() {
		first := fetch("acme-test")
		body := resource("acme-test")
		body["status"] = "Active"

		answer := update("acme-test", body)
		second := fetch("acme-test")

		Expect(answer.status).To(Equal(http.StatusOK))
		Expect(answer.body).To(BeEmpty())
		Expect(second).To(HaveKeyWithValue("status", "Active"))
		Expect(second["versionId"]).To(BeNumerically(">", first["versionId"]))
		Expect(second["createdAt"]).To(Equal(first["createdAt"]))
	})

	It("adds a new version even when nothing changed", func() {
		first := fetch("acme-test")

		update("acme-test", resource("acme-test"))

		Expect(fetch("acme-test")["versionId"]).To(BeNumerically(">", first["versionId"]))
	})

	It("replaces the whole resource, so an omitted field is gone", func() {
		body := resource("acme-test")
		body["homepage"] = "https://example.com"
		update("acme-test", body)

		update("acme-test", resource("acme-test"))

		Expect(fetch("acme-test")).NotTo(HaveKey("homepage"))
	})

	It("answers an unknown id with 404, and refuses an id that differs from the body's", func() {
		Expect(update("acme-nothing", resource("acme-nothing")).status).To(Equal(http.StatusNotFound))

		mismatch := update("acme-test", resource("acme-other"))

		Expect(mismatch.status).To(Equal(http.StatusBadRequest))
		Expect(mismatch.body).To(Equal(`"Id in path does not match ID in resource"`))
	})

	It("needs title, description, contact points and owner", func() {
		body := resource("acme-test")
		delete(body, "title")
		delete(body, "contactPoints")

		answer := update("acme-test", body)

		Expect(answer.errors()).To(Equal(map[string][]string{
			"Title":         {"The Title field is required."},
			"ContactPoints": {"The ContactPoints field is required."},
		}))
	})

	It("only checks the owner in the body, so it can change a resource another organisation owns", func() {
		Expect(mock.SetResource(resource(otherResource, ownedBy(otherOrg, otherOrgCode)))).To(Succeed())

		answer := update(otherResource, resource(otherResource))

		Expect(answer.status).To(Equal(http.StatusOK))
		Expect(fetch(otherResource)["hasCompetentAuthority"]).To(HaveKeyWithValue("organization", ourOrg))
	})

	It("keeps a withdrawn resource", func() {
		body := resource("acme-test")
		delete(body, "rightDescription")
		body["delegable"] = false
		body["visible"] = false
		body["status"] = "Withdrawn"

		Expect(update("acme-test", body).status).To(Equal(http.StatusOK))

		stored := fetch("acme-test")
		Expect(stored).To(HaveKeyWithValue("status", "Withdrawn"))
		Expect(stored).To(HaveKeyWithValue("visible", false))
	})
})
