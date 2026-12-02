package argocd_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	lua "github.com/yuin/gopher-lua"
	"sigs.k8s.io/yaml"
)

// toLua converts a decoded YAML value the way Argo CD hands a resource to a health check
func toLua(L *lua.LState, value any) lua.LValue {
	switch v := value.(type) {
	case map[string]any:
		table := L.NewTable()
		for key, item := range v {
			table.RawSetString(key, toLua(L, item))
		}
		return table
	case []any:
		table := L.NewTable()
		for _, item := range v {
			table.Append(toLua(L, item))
		}
		return table
	case string:
		return lua.LString(v)
	case float64:
		return lua.LNumber(v)
	case bool:
		return lua.LBool(v)
	default:
		return lua.LNil
	}
}

var _ = DescribeTable("maps the conditions to Argo CD health",
	func(file, status, message string) {
		raw, err := os.ReadFile(filepath.Join("testdata", file))
		Expect(err).NotTo(HaveOccurred())
		var obj map[string]any
		Expect(yaml.Unmarshal(raw, &obj)).To(Succeed())
		L := lua.NewState()
		defer L.Close()
		L.SetGlobal("obj", toLua(L, obj))

		Expect(L.DoFile("health.lua")).To(Succeed())

		health, ok := L.Get(-1).(*lua.LTable)
		Expect(ok).To(BeTrue(), "health.lua must return a table")
		Expect(health.RawGetString("status").String()).To(Equal(status))
		Expect(health.RawGetString("message").String()).To(Equal(message))
	},
	Entry("before Altinnator has looked at it", "no-status.yaml", "Progressing", "Waiting for Altinnator"),
	Entry("when the spec has changed since the last sync", "stale.yaml", "Progressing", "Waiting for Altinnator"),
	Entry("when Altinn failed", "failed.yaml", "Degraded",
		"creating resource kv-matrikkel-brukernavn in Altinn: responded 503"),
	Entry("when Altinn rejected it", "rejected.yaml", "Degraded", "responded 400: Missing title in nn"),
	Entry("when it is withdrawn in Altinn", "withdrawn.yaml", "Degraded",
		"resource kv-matrikkel-brukernavn: withdrawn in Altinn, so it cannot be delegated"),
	Entry("when Altinn matches the spec", "synced.yaml", "Healthy", "The resource in Altinn matches the spec"),
	Entry("when it overwrote changes made in Altinn", "drift.yaml", "Healthy",
		"Overwrote changes made in Altinn to: title, policy"),
)
