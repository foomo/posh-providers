package golang

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCommonPathPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		values []string
		want   string
	}{
		{nil, ""},
		{[]string{"example.com/a/cmd"}, ""},
		{[]string{"example.com/a/cmd", "example.com/a/cli"}, "example.com/a/"},
		{[]string{"example.com/site/x", "example.com/stock/y"}, "example.com/"},
		{[]string{"a/x", "b/y"}, ""},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, commonPathPrefix(tt.values), tt.values)
	}
}
