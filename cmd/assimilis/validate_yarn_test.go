package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequiredYarnPackages(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		lock string
		want []string
	}{
		{
			name: "classic aliases",
			lock: `# yarn lockfile v1

"alias@npm:example@^1.0.0":
  version "1.2.3"

"@scope/pkg@^2.0.0":
  version "2.1.0"
`,
			want: []string{"example@1.2.3", "@scope/pkg@2.1.0"},
		},
		{
			name: "modern",
			lock: `__metadata:
  version: 10

"@scope/pkg@npm:^2.0.0":
  version: 2.1.0
  resolution: "@scope/pkg@npm:2.1.0"

"app@workspace:.":
  version: 0.0.0-use.local
  resolution: "app@workspace:."
`,
			want: []string{"@scope/pkg@2.1.0"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			required, err := requiredYarnPackages(t.Context(), []byte(test.lock))
			require.NoError(t, err)
			require.ElementsMatch(t, test.want, required)
		})
	}
}
