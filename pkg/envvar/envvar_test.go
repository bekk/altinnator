package envvar_test

import (
	"os"
	"testing"
	"time"

	"github.com/kartverket/altinnator/pkg/envvar"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestEnvvar(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Envvar Suite")
}

// setEnv sets an environment variable for one spec, and restores it afterwards.
func setEnv(key, value string) {
	old, had := os.LookupEnv(key)
	Expect(os.Setenv(key, value)).To(Succeed())
	DeferCleanup(func() {
		if had {
			Expect(os.Setenv(key, old)).To(Succeed())
		} else {
			Expect(os.Unsetenv(key)).To(Succeed())
		}
	})
}

func unsetEnv(key string) {
	setEnv(key, "")
	Expect(os.Unsetenv(key)).To(Succeed())
}

var _ = Describe("Load", func() {
	BeforeEach(func() {
		setEnv("ALTINNATOR_ALTINN_PLATFORM_BASE_URL", "https://platform.tt02.altinn.no")
		setEnv("ALTINNATOR_ALTINN_ORG_NUMBER", "123456789")
		setEnv("ALTINNATOR_ALTINN_ORG_CODE", "abc")
		unsetEnv("ALTINNATOR_ALTINN_TIMEOUT")
	})

	It("reads the Altinn platform base URL", func() {
		Expect(envvar.Load()).To(Succeed())

		Expect(envvar.Get().AltinnPlatformBaseURL).To(Equal("https://platform.tt02.altinn.no"))
	})

	It("requires the Altinn platform base URL", func() {
		unsetEnv("ALTINNATOR_ALTINN_PLATFORM_BASE_URL")

		Expect(envvar.Load()).To(MatchError(ContainSubstring("ALTINNATOR_ALTINN_PLATFORM_BASE_URL")))
	})

	It("refuses a blank Altinn platform base URL", func() {
		setEnv("ALTINNATOR_ALTINN_PLATFORM_BASE_URL", "  ")

		Expect(envvar.Load()).To(MatchError("ALTINNATOR_ALTINN_PLATFORM_BASE_URL must not be blank"))
	})

	It("reads the organization number and org code", func() {
		Expect(envvar.Load()).To(Succeed())

		Expect(envvar.Get().AltinnOrgNumber).To(Equal("123456789"))
		Expect(envvar.Get().AltinnOrgCode).To(Equal("abc"))
	})

	It("requires the organization number", func() {
		unsetEnv("ALTINNATOR_ALTINN_ORG_NUMBER")

		Expect(envvar.Load()).To(MatchError(ContainSubstring("ALTINNATOR_ALTINN_ORG_NUMBER")))
	})

	It("refuses a blank organization number", func() {
		setEnv("ALTINNATOR_ALTINN_ORG_NUMBER", "  ")

		Expect(envvar.Load()).To(MatchError("ALTINNATOR_ALTINN_ORG_NUMBER must not be blank"))
	})

	It("requires the org code", func() {
		unsetEnv("ALTINNATOR_ALTINN_ORG_CODE")

		Expect(envvar.Load()).To(MatchError(ContainSubstring("ALTINNATOR_ALTINN_ORG_CODE")))
	})

	It("refuses a blank org code", func() {
		setEnv("ALTINNATOR_ALTINN_ORG_CODE", "  ")

		Expect(envvar.Load()).To(MatchError("ALTINNATOR_ALTINN_ORG_CODE must not be blank"))
	})

	It("waits 30 seconds for Altinn unless told otherwise", func() {
		Expect(envvar.Load()).To(Succeed())

		Expect(envvar.Get().AltinnTimeout).To(Equal(30 * time.Second))
	})

	It("reads the Altinn timeout", func() {
		setEnv("ALTINNATOR_ALTINN_TIMEOUT", "1m30s")

		Expect(envvar.Load()).To(Succeed())

		Expect(envvar.Get().AltinnTimeout).To(Equal(90 * time.Second))
	})

	It("refuses an Altinn timeout of zero, which would wait forever", func() {
		setEnv("ALTINNATOR_ALTINN_TIMEOUT", "0s")

		Expect(envvar.Load()).To(MatchError("ALTINNATOR_ALTINN_TIMEOUT must be positive"))
	})
})
