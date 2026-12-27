package storetest

import (
	"strings"
	"testing"
)

func TestSameImage(t *testing.T) {
	for _, tc := range []struct {
		name, running string
		refused       bool
	}{
		{"the image the tests run on", image, false},
		{"an earlier major version", "postgres:18-alpine", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := sameImage(tc.running)
			if (err != nil) != tc.refused {
				t.Fatalf("sameImage(%q) = %v", tc.running, err)
			}
			if tc.refused && !strings.Contains(err.Error(), "docker rm -fv "+containerName) {
				t.Errorf("the error does not say how to remove the container: %v", err)
			}
		})
	}
}
