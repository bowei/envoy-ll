package protodocs

import (
	"strings"
	"testing"
)

func TestCleanCommentDirectivesAndRST(t *testing.T) {
	raw := ` [#protodoc-title: Demo Filter]
 [#extension: envoy.filters.http.demo]
 [#extension-category: envoy.filters.http]
 [#next-free-field: 9]
 [#comment: internal TODO]
 Configures :ref:` + "`Cluster <envoy_v3_api_msg_config.cluster.v3.Cluster>`" + ` and
 :ref:` + "`connect_timeout <envoy_v3_api_field_config.cluster.v3.Cluster.connect_timeout>`" + `
 with ` + "``inline_code``" + `.

 .. note::
   Important note line one
   line two.

 .. code-block:: yaml

   name: demo
`
	doc, meta := cleanComment(raw)
	if meta.Title != "Demo Filter" {
		t.Errorf("Title = %q", meta.Title)
	}
	if meta.Extension != "envoy.filters.http.demo" {
		t.Errorf("Extension = %q", meta.Extension)
	}
	if meta.ExtensionCategory != "envoy.filters.http" {
		t.Errorf("ExtensionCategory = %q", meta.ExtensionCategory)
	}
	for _, forbidden := range []string{"[#next-free-field", "[#comment", "[#protodoc-title", ":ref:"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("doc still contains %q:\n%s", forbidden, doc)
		}
	}
	for _, want := range []string{
		"[Cluster](proto:envoy.config.cluster.v3.Cluster)",
		"[connect_timeout](proto:envoy.config.cluster.v3.Cluster#connect_timeout)",
		"`inline_code`",
		"> **Note:** Important note line one line two.",
		"```yaml\nname: demo\n```",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("doc missing %q:\n%s", want, doc)
		}
	}
}
