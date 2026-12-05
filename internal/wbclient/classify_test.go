package wbclient

import "testing"

func TestClassify_Table(t *testing.T) {
	cases := []struct {
		status int
		want   Classification
	}{
		{200, ClassSuccess},
		{201, ClassSuccess},
		{204, ClassSuccess}, // accepted API limitation: an invalid item may also silently 204, see plan 6/7.2
		{400, ClassAttention},
		{401, ClassFatal},
		{403, ClassFatal},
		{404, ClassFatal},
		{409, ClassRetry},
		{413, ClassAttention}, // "bug in our code, not the product" per plan; never retried forever either way
		{422, ClassAttention},
		{429, ClassRetry},
		{500, ClassRetry},
		{502, ClassRetry},
		{503, ClassRetry},
	}
	for _, c := range cases {
		if got := Classify(c.status); got != c.want {
			t.Errorf("Classify(%d) = %v, want %v", c.status, got, c.want)
		}
	}
}
