package schemadiff_test

import (
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/protodocs/schemadiff"
)

func TestDiffDocIndex(t *testing.T) {
	oldIdx := protodocs.NewDocIndex()
	oldIdx.EnvoyVersion = "v1.40.0"
	oldIdx.Messages["envoy.config.cluster.v3.Cluster"] = &protodocs.MessageDoc{
		Fields: map[string]*protodocs.FieldDoc{
			"name":            {Type: "string"},
			"connect_timeout": {Type: "google.protobuf.Duration", TypeRef: "google.protobuf.Duration"},
			"removed_field":   {Type: "bool"},
		},
	}
	oldIdx.Messages["envoy.config.route.v3.RetryPolicy"] = &protodocs.MessageDoc{
		Fields: map[string]*protodocs.FieldDoc{
			"retry_on": {Type: "string"},
		},
	}

	newIdx := protodocs.NewDocIndex()
	newIdx.EnvoyVersion = "v1.41.0"
	newIdx.Messages["envoy.config.cluster.v3.Cluster"] = &protodocs.MessageDoc{
		Fields: map[string]*protodocs.FieldDoc{
			"name":              {Type: "string"},
			"connect_timeout":   {Type: "google.protobuf.Duration", TypeRef: "google.protobuf.Duration", Deprecated: true},
			"tls":               {Type: "string"}, // collides with reservedTier1Keys
			"max_buffer_window": {Type: "uint32"}, // byte-size candidate
		},
	}
	newIdx.Messages["envoy.config.route.v3.RetryPolicy"] = &protodocs.MessageDoc{
		Fields: map[string]*protodocs.FieldDoc{
			"retry_on": {Type: "string"},
			"attempts": {Type: "uint32"}, // collides with reservedTier1Keys even when not in Tier1Messages
		},
	}
	newIdx.Messages["envoy.extensions.filters.http.demo.v3.Demo"] = &protodocs.MessageDoc{
		Extension:         "envoy.filters.http.demo",
		ExtensionCategory: "envoy.filters.http",
		Fields: map[string]*protodocs.FieldDoc{
			"enabled": {Type: "bool"},
		},
	}

	diff := schemadiff.DiffDocIndex(oldIdx, newIdx, schemadiff.DiffOptions{
		Tier1Messages: map[string]bool{
			"envoy.config.cluster.v3.Cluster": true,
		},
		ReservedTier1Keys: map[string]map[string]bool{
			"envoy.config.cluster.v3.Cluster":   {"tls": true},
			"envoy.config.route.v3.RetryPolicy": {"attempts": true},
		},
	})

	if len(diff.AddedMessages) != 1 || diff.AddedMessages[0] != "envoy.extensions.filters.http.demo.v3.Demo" {
		t.Errorf("AddedMessages = %v", diff.AddedMessages)
	}
	if len(diff.NewExtensions) != 1 || diff.NewExtensions[0].Extension != "envoy.filters.http.demo" {
		t.Errorf("NewExtensions = %+v", diff.NewExtensions)
	}
	if len(diff.RemovedFields) != 1 || diff.RemovedFields[0].Field != "removed_field" {
		t.Errorf("RemovedFields = %+v", diff.RemovedFields)
	}
	if len(diff.DeprecatedFields) != 1 || diff.DeprecatedFields[0].Field != "connect_timeout" {
		t.Errorf("DeprecatedFields = %+v", diff.DeprecatedFields)
	}
	if len(diff.ReservedCollisions) != 2 ||
		!strings.Contains(diff.ReservedCollisions[0], "Cluster.tls") ||
		!strings.Contains(diff.ReservedCollisions[1], "RetryPolicy.attempts") {
		t.Errorf("ReservedCollisions = %v", diff.ReservedCollisions)
	}
	if len(diff.ByteSizeCandidates) != 1 || diff.ByteSizeCandidates[0].Field != "max_buffer_window" {
		t.Errorf("ByteSizeCandidates = %+v", diff.ByteSizeCandidates)
	}
	md := diff.FormatMarkdown()
	for _, want := range []string{
		"# Envoy Schema Upgrade Report (v1.40.0 -> v1.41.0)",
		"ACTION REQUIRED",
		"envoy.filters.http.demo",
		"max_buffer_window",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatMarkdown() missing %q:\n%s", want, md)
		}
	}
}
