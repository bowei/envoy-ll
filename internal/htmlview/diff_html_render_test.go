package htmlview

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func loadDOMHarnessPrefix(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "dom_harness.js"))
	if err != nil {
		t.Fatalf("read testdata/dom_harness.js: %v", err)
	}
	return string(raw)
}

func extractProtoDocsPayload(t *testing.T, htmlDoc string) *DocsPayload {
	t.Helper()
	const openTag = `<script id="ell-protodocs" type="application/json">`
	s := strings.Index(htmlDoc, openTag)
	if s < 0 {
		t.Fatal("HTML missing #ell-protodocs JSON script block")
	}
	s += len(openTag)
	e := strings.Index(htmlDoc[s:], `</script>`)
	if e < 0 {
		t.Fatal("HTML missing closing </script> for #ell-protodocs")
	}
	payload, err := UnmarshalDocsPayload([]byte(htmlDoc[s : s+e]))
	if err != nil {
		t.Fatalf("invalid #ell-protodocs JSON: %v", err)
	}
	return payload
}

// =============================================================================
// Strict HTML5 Structure, Balance, Unique-ID & Referential Integrity Validator
// =============================================================================

var (
	htmlTagRe  = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9-]*)(\s[^>]*)?(/?)>`)
	htmlAttrRe = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)
)

var htmlVoidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

type parsedHTMLStats struct {
	ids          map[string]int
	hrefAnchors  []string
	dataTargets  []string
	dataFroms    []string
	backrefsFor  []string
	toggleRefs   []string
	backrefsJSON map[string]diffBackrefGroup
	dataflowJSON *dataflowGraph
	inlineJS     string
}

func validateDiffHTMLDocument(t *testing.T, htmlDoc string) parsedHTMLStats {
	t.Helper()

	if !strings.HasPrefix(htmlDoc, "<!DOCTYPE html>") {
		t.Fatalf("HTML does not start with <!DOCTYPE html>")
	}
	if !strings.HasSuffix(strings.TrimSpace(htmlDoc), "</html>") {
		t.Fatalf("HTML does not end with </html>")
	}

	stats := parsedHTMLStats{
		ids: make(map[string]int),
	}

	// Extract #ell-backrefs JSON and inline <script> JS, and strip raw-text <style>/<script> bodies
	// before checking tag balance so `<` inside JS/CSS cannot confuse the HTML tokenizer.
	var cleaned strings.Builder
	cleaned.Grow(len(htmlDoc))
	pos := 0
	for pos < len(htmlDoc) {
		lowerRest := strings.ToLower(htmlDoc[pos:])
		nextStyle := strings.Index(lowerRest, "<style")
		nextScript := strings.Index(lowerRest, "<script")
		nextRaw := -1
		rawTag := ""
		if nextStyle >= 0 && (nextScript < 0 || nextStyle < nextScript) {
			nextRaw = nextStyle
			rawTag = "style"
		} else if nextScript >= 0 {
			nextRaw = nextScript
			rawTag = "script"
		}
		if nextRaw < 0 {
			cleaned.WriteString(htmlDoc[pos:])
			break
		}
		cleaned.WriteString(htmlDoc[pos : pos+nextRaw])
		tagStart := pos + nextRaw
		openEnd := strings.IndexByte(htmlDoc[tagStart:], '>')
		if openEnd < 0 {
			t.Fatalf("unterminated <%s> open tag", rawTag)
		}
		openTag := htmlDoc[tagStart : tagStart+openEnd+1]
		bodyStart := tagStart + openEnd + 1
		closeNeedle := "</" + rawTag + ">"
		closeRel := strings.Index(strings.ToLower(htmlDoc[bodyStart:]), closeNeedle)
		if closeRel < 0 {
			t.Fatalf("missing closing %s tag", closeNeedle)
		}
		body := htmlDoc[bodyStart : bodyStart+closeRel]
		if rawTag == "script" {
			if strings.Contains(openTag, `id="ell-backrefs"`) {
				if err := json.Unmarshal([]byte(body), &stats.backrefsJSON); err != nil {
					t.Fatalf("invalid #ell-backrefs JSON: %v\nbody: %s", err, body)
				}
			} else if strings.Contains(openTag, `id="ell-protodocs"`) {
				if _, err := UnmarshalDocsPayload([]byte(body)); err != nil {
					t.Fatalf("invalid #ell-protodocs JSON: %v", err)
				}
			} else if strings.Contains(openTag, `id="ell-dataflow"`) {
				var df dataflowGraph
				if err := json.Unmarshal([]byte(body), &df); err != nil {
					t.Fatalf("invalid #ell-dataflow JSON: %v\nbody: %s", err, body)
				}
				stats.dataflowJSON = &df
			} else if !strings.Contains(openTag, `type="application/json"`) {
				stats.inlineJS += body + "\n"
			}
		}
		// Keep open and close tags for attribute & balance verification, omitting raw text body.
		cleaned.WriteString(openTag)
		cleaned.WriteString(htmlDoc[bodyStart+closeRel : bodyStart+closeRel+len(closeNeedle)])
		pos = bodyStart + closeRel + len(closeNeedle)
	}

	// Verify exact tag balance and collect IDs / link targets.
	var stack []string
	matches := htmlTagRe.FindAllStringSubmatch(cleaned.String(), -1)
	if len(matches) == 0 {
		t.Fatalf("no HTML tags found")
	}
	for _, m := range matches {
		isClose := m[1] == "/"
		tag := strings.ToLower(m[2])
		attrs := m[3]
		selfClose := m[4] == "/"

		if isClose {
			if len(stack) == 0 {
				t.Fatalf("unexpected closing tag </%s> with empty stack", tag)
			}
			top := stack[len(stack)-1]
			if top != tag {
				t.Fatalf("mismatched closing tag </%s>, expected </%s> (stack=%v)", tag, top, stack)
			}
			stack = stack[:len(stack)-1]
			continue
		}

		if !htmlVoidTags[tag] && !selfClose {
			stack = append(stack, tag)
		}

		for _, am := range htmlAttrRe.FindAllStringSubmatch(attrs, -1) {
			k, v := am[1], am[2]
			switch k {
			case "id":
				stats.ids[v]++
			case "href":
				if strings.HasPrefix(v, "#") {
					stats.hrefAnchors = append(stats.hrefAnchors, v[1:])
				}
			case "data-target":
				stats.dataTargets = append(stats.dataTargets, v)
			case "data-from":
				stats.dataFroms = append(stats.dataFroms, v)
			case "data-backrefs-for":
				stats.backrefsFor = append(stats.backrefsFor, v)
			case "data-toggle-refs":
				stats.toggleRefs = append(stats.toggleRefs, v)
			}
		}
	}
	if len(stack) != 0 {
		t.Fatalf("unclosed HTML tags at EOF: %v", stack)
	}

	// Zero duplicate IDs.
	for id, count := range stats.ids {
		if count != 1 {
			t.Errorf("duplicate HTML id %q (count=%d)", id, count)
		}
	}

	// 100% referential integrity.
	for _, target := range stats.hrefAnchors {
		if stats.ids[target] == 0 {
			t.Errorf("broken href=#%s (no matching id in document)", target)
		}
	}
	for _, target := range stats.dataTargets {
		if stats.ids[target] == 0 {
			t.Errorf("broken data-target=%q (no matching id in document)", target)
		}
	}
	for _, from := range stats.dataFroms {
		if stats.ids[from] == 0 {
			t.Errorf("broken data-from=%q (no matching id in document)", from)
		}
	}
	for _, defID := range stats.backrefsFor {
		if stats.ids[defID] == 0 {
			t.Errorf("broken data-backrefs-for=%q (no matching id in document)", defID)
		}
	}
	for _, defID := range stats.toggleRefs {
		if stats.ids[defID] == 0 {
			t.Errorf("broken data-toggle-refs=%q (no matching def id)", defID)
		}
		if stats.ids["refs-list-"+defID] == 0 {
			t.Errorf("broken data-toggle-refs=%q (missing id=%q)", defID, "refs-list-"+defID)
		}
	}
	for defID, grp := range stats.backrefsJSON {
		if stats.ids[defID] == 0 {
			t.Errorf("#ell-backrefs key %q has no matching id in document", defID)
		}
		for _, br := range grp.Refs {
			if stats.ids[br.RefID] == 0 {
				t.Errorf("#ell-backrefs[%q] refId %q has no matching id in document", defID, br.RefID)
			}
		}
	}

	if stats.dataflowJSON == nil {
		t.Errorf("missing #ell-dataflow JSON payload in document")
	} else {
		validateDataflowGraphIntegrity(t, stats.dataflowJSON, stats.ids)
	}

	return stats
}

func validateDataflowGraphIntegrity(t *testing.T, df *dataflowGraph, domIDs map[string]int) {
	t.Helper()
	nodeIDs := make(map[string]map[string]bool, len(df.Nodes))
	subIDs := make(map[string]bool)
	for _, n := range df.Nodes {
		if n.ID == "" {
			t.Errorf("#ell-dataflow node missing ID: %+v", n)
			continue
		}
		if _, dup := nodeIDs[n.ID]; dup {
			t.Errorf("#ell-dataflow duplicate node ID %q", n.ID)
		}
		subs := make(map[string]bool, len(n.SubNodes))
		nodeIDs[n.ID] = subs
		if n.Anchor != "" && domIDs[n.Anchor] == 0 {
			t.Errorf("#ell-dataflow node %q (%s %q) anchor %q has no matching DOM id", n.ID, n.Kind, n.Name, n.Anchor)
		}
		for _, ra := range n.RefAnchors {
			if ra != "" && domIDs[ra] == 0 {
				t.Errorf("#ell-dataflow node %q refAnchor %q has no matching DOM id", n.ID, ra)
			}
		}
		for _, sn := range n.SubNodes {
			if sn.ID == "" {
				t.Errorf("#ell-dataflow node %q has sub-node with empty ID", n.ID)
				continue
			}
			if subIDs[sn.ID] {
				t.Errorf("#ell-dataflow duplicate sub-node ID %q", sn.ID)
			}
			subIDs[sn.ID] = true
			subs[sn.ID] = true
			if sn.Anchor != "" && domIDs[sn.Anchor] == 0 {
				t.Errorf("#ell-dataflow sub-node %q (%s %q on %q) anchor %q has no matching DOM id", sn.ID, sn.Kind, sn.Label, n.Name, sn.Anchor)
			}
		}
	}
	edgeIDs := make(map[string]bool, len(df.Edges))
	for _, e := range df.Edges {
		if e.ID == "" {
			t.Errorf("#ell-dataflow edge missing ID: %+v", e)
		} else if edgeIDs[e.ID] {
			t.Errorf("#ell-dataflow duplicate edge ID %q", e.ID)
		}
		edgeIDs[e.ID] = true
		fromSubs, okFrom := nodeIDs[e.FromNode]
		if !okFrom {
			t.Errorf("#ell-dataflow edge %q references unknown fromNode %q", e.ID, e.FromNode)
		} else if e.FromSub != "" && !fromSubs[e.FromSub] {
			t.Errorf("#ell-dataflow edge %q references unknown fromSub %q on node %q", e.ID, e.FromSub, e.FromNode)
		}
		toSubs, okTo := nodeIDs[e.ToNode]
		if !okTo {
			t.Errorf("#ell-dataflow edge %q references unknown toNode %q", e.ID, e.ToNode)
		} else if e.ToSub != "" && !toSubs[e.ToSub] {
			t.Errorf("#ell-dataflow edge %q references unknown toSub %q on node %q", e.ID, e.ToSub, e.ToNode)
		}
		if e.Anchor != "" && domIDs[e.Anchor] == 0 {
			t.Errorf("#ell-dataflow edge %q (%s %s->%s) anchor %q has no matching DOM id", e.ID, e.Kind, e.FromNode, e.ToNode, e.Anchor)
		}
	}
}

func parseAndDiff(t *testing.T, leftSrc, rightSrc string) *elldiff.DocumentDiff {
	t.Helper()
	lf, lDiags := syntax.Parse("a.ell", []byte(leftSrc))
	if len(lDiags) > 0 {
		t.Fatalf("left parse errors: %v", lDiags)
	}
	rf, rDiags := syntax.Parse("b.ell", []byte(rightSrc))
	if len(rDiags) > 0 {
		t.Fatalf("right parse errors: %v", rDiags)
	}
	return elldiff.CompareFiles(lf, rf)
}

// =============================================================================
// Tests
// =============================================================================

func TestDiffHTMLRenderStatusMatrixAndNilSafety(t *testing.T) {
	sameSrc := `envoy_api = "v3"
cluster "backend" {
  type = STATIC
  connect_timeout = 5s
}
`
	changedSrc := `envoy_api = "v3"
cluster "backend" {
  type = STATIC
  connect_timeout = 10s
}
`
	noChangeDiff := parseAndDiff(t, sameSrc, sameSrc)
	hasChangeDiff := parseAndDiff(t, sameSrc, changedSrc)

	// Quadrant 1: XDSReportEquivalent=true, HasChanges=false
	t.Run("equiv_no_changes", func(t *testing.T) {
		out := RenderDiff(noChangeDiff, DiffOptions{
			LeftTitle:           "left.ell",
			RightTitle:          "right.ell",
			ThemeName:           "dark",
			ShowLineNumbers:     true,
			XDSReportEquivalent: true,
		})
		validateDiffHTMLDocument(t, out)
		if !strings.Contains(out, `Equivalent · 0 changes`) {
			t.Errorf("expected 'Equivalent · 0 changes' badge")
		}
		if !strings.Contains(out, `No structural differences between A and B.`) {
			t.Errorf("expected equivalent empty-changes banner text")
		}
		if !strings.Contains(out, `id="btn-next-change" type="button" disabled`) {
			t.Errorf("expected #btn-next-change disabled when 0 hunks")
		}
		if !strings.Contains(out, `id="btn-prev-change" type="button" disabled`) {
			t.Errorf("expected #btn-prev-change disabled when 0 hunks")
		}
	})

	// Quadrant 2: XDSReportEquivalent=true, HasChanges=true
	t.Run("equiv_with_changes", func(t *testing.T) {
		out := RenderDiff(hasChangeDiff, DiffOptions{
			LeftTitle:           "left.ell",
			RightTitle:          "right.ell",
			ThemeName:           "dark",
			ShowLineNumbers:     true,
			XDSReportEquivalent: true,
		})
		validateDiffHTMLDocument(t, out)
		if !strings.Contains(out, `class="meta-badge meta-equiv"`) || !strings.Contains(out, `>xDS equivalent</span>`) {
			t.Errorf("expected xDS equivalent badge alongside stat pills")
		}
		if !strings.Contains(out, `class="stat-pills"`) {
			t.Errorf("expected stat pills when HasChanges is true")
		}
	})

	// Quadrant 3: XDSReportEquivalent=false, HasChanges=true
	t.Run("differs_with_changes", func(t *testing.T) {
		out := RenderDiff(hasChangeDiff, DiffOptions{
			LeftTitle:           "left.ell",
			RightTitle:          "right.ell",
			ThemeName:           "dark",
			ShowLineNumbers:     true,
			XDSReportEquivalent: false,
			XDSDiffCount:        1,
		})
		validateDiffHTMLDocument(t, out)
		if !strings.Contains(out, `class="stat-pills"`) {
			t.Errorf("expected stat pills")
		}
		if strings.Contains(out, `>xDS equivalent</span>`) || strings.Contains(out, `0 structural changes · xDS differs`) {
			t.Errorf("unexpected equivalent/0-change badge in differs_with_changes quadrant")
		}
		if strings.Contains(out, `id="btn-next-change" type="button" disabled`) {
			t.Errorf("#btn-next-change should be enabled when hunks exist")
		}
	})

	// Quadrant 4: XDSReportEquivalent=false, HasChanges=false
	t.Run("differs_no_structural_changes", func(t *testing.T) {
		out := RenderDiff(noChangeDiff, DiffOptions{
			LeftTitle:           "left.ell",
			RightTitle:          "right.ell",
			ThemeName:           "dark",
			ShowLineNumbers:     true,
			XDSReportEquivalent: false,
			XDSReportSummary:    "1 xDS field differs in cluster.backend",
			XDSDiffCount:        1,
		})
		validateDiffHTMLDocument(t, out)
		if !strings.Contains(out, `class="meta-badge meta-xds-diff"`) || !strings.Contains(out, `>0 structural changes · xDS differs</span>`) {
			t.Errorf("expected '0 structural changes · xDS differs' badge")
		}
		if strings.Contains(out, `Equivalent · 0 changes`) {
			t.Errorf("must NEVER display 'Equivalent' when XDSReportEquivalent is false")
		}
		if !strings.Contains(out, `No structural ELL differences, but Envoy xDS differs: 1 xDS field differs in cluster.backend`) {
			t.Errorf("expected xDS-differs empty banner message")
		}
	})

	// Nil DocumentDiff safety
	t.Run("nil_diff", func(t *testing.T) {
		out := RenderDiff(nil, DiffOptions{XDSReportEquivalent: true})
		validateDiffHTMLDocument(t, out)
	})
}

func TestDiffHTMLRenderAllSixThemesAndJSValidation(t *testing.T) {
	diff := parseAndDiff(t, `cluster "a" { type = STATIC }`, `cluster "a" { type = STRICT_DNS }`)

	for _, theme := range ThemeNames {
		t.Run(theme, func(t *testing.T) {
			out := RenderDiff(diff, DiffOptions{
				LeftTitle:       "a.ell",
				RightTitle:      "b.ell",
				ThemeName:       theme,
				ShowLineNumbers: true,
			})
			stats := validateDiffHTMLDocument(t, out)
			if !strings.Contains(out, `data-theme="`+theme+`"`) {
				t.Errorf("missing data-theme=%q", theme)
			}
			if !strings.Contains(out, `<option value="`+theme+`" selected>`) {
				t.Errorf("missing selected theme option for %q", theme)
			}
			for _, cssVar := range []string{"--diff-add-bg:", "--diff-del-bg:", "--diff-mod-bg:", "--diff-add-border:", "--diff-del-border:"} {
				if strings.Count(out, cssVar) < len(ThemeNames) {
					t.Errorf("expected CSS var %s defined in all %d themes, found %d", cssVar, len(ThemeNames), strings.Count(out, cssVar))
				}
			}
			// Verify JS syntax with Node.js on the first theme if node is installed.
			if theme == "dark" {
				if nodePath, err := exec.LookPath("node"); err == nil {
					cmd := exec.Command(nodePath, "-e", "new Function(require('fs').readFileSync(0,'utf8'));")
					cmd.Stdin = strings.NewReader(stats.inlineJS)
					if outBytes, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("embedded JS failed syntax check in node: %v\n%s", err, string(outBytes))
					}
				}
			}
		})
	}

	// Unknown theme falls back to dark and ShowLineNumbers=false adds hide-ln.
	out := RenderDiff(diff, DiffOptions{ThemeName: "nonexistent", ShowLineNumbers: false})
	validateDiffHTMLDocument(t, out)
	if !strings.Contains(out, `data-theme="dark"`) {
		t.Errorf("unknown theme should fall back to dark")
	}
	if !strings.Contains(out, `id="ell-code" class="ell-code hide-ln"`) {
		t.Errorf("ShowLineNumbers=false should add hide-ln class")
	}
}

func TestDiffHTMLRenderMultiDefCollisionAcrossSides(t *testing.T) {
	left := `
%type_alias {
  pb = "google.protobuf"
}
listener "http" {
  address = "0.0.0.0:80"
  matcher = typed pb.StringValue {
    value = "default"
  }
  filter_chain "default" {
    tcp_proxy {
      cluster = "c1"
    }
  }
}
cluster "c1" {
  type = STATIC
}
`
	right := `
%type_alias {
  pb = "google.protobuf"
}
listener "https" {
  address = "0.0.0.0:443"
  matcher = typed pb.StringValue {
    value = "default"
  }
  filter_chain "default" {
    tcp_proxy {
      cluster = "c1"
    }
  }
}
cluster "c1" {
  type = STATIC
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{LeftTitle: "a.ell", RightTitle: "b.ell", ShowLineNumbers: true})
	stats := validateDiffHTMLDocument(t, out)

	// Both filter_chain "default" definitions must exist with distinct IDs.
	if stats.ids["def-filter_chain-default"] != 1 {
		t.Fatalf("missing def-filter_chain-default in ids")
	}
	if stats.ids["def-filter_chain-default-2"] != 1 {
		t.Fatalf("missing def-filter_chain-default-2 in ids (multi-def collision lost!)")
	}

	// Both filter_chains must have backreferences from their respective side!
	br1 := stats.backrefsJSON["def-filter_chain-default"]
	br2 := stats.backrefsJSON["def-filter_chain-default-2"]
	if len(br1.Refs) != 1 || len(br2.Refs) != 1 {
		t.Fatalf("expected 1 side-scoped backref on each filter_chain 'default', got br1=%+v br2=%+v", br1, br2)
	}
	// Verify side-scoping: removed ref links to removed def, added ref links to added def.
	if br1.Diff == br2.Diff {
		t.Errorf("expected one removed and one added filter_chain def, got %q and %q", br1.Diff, br2.Diff)
	}
	if br1.Refs[0].Diff != br1.Diff {
		t.Errorf("br1 ref diff %q did not match def diff %q", br1.Refs[0].Diff, br1.Diff)
	}
	if br2.Refs[0].Diff != br2.Diff {
		t.Errorf("br2 ref diff %q did not match def diff %q", br2.Refs[0].Diff, br2.Diff)
	}
}

func TestDiffHTMLRenderAllReferenceScenariosAndForms(t *testing.T) {
	left := `
%type_alias {
  core = "envoy.config.core.v3"
  old_alias = "envoy.extensions.old.v3"
  pb = "google.protobuf"
}

%let $cb_shared = {
  default {
    max_connections = 100
  }
}
%let $cb_removed = {
  default {
    max_connections = 50
  }
}
%let $timeout_mod = 5s

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain "fc_keep" {
    tls {
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        path_config_source.path = "/old/sds.yaml"
      })
    }
    http_connection_manager {
      rds {
        route_config_name = "rc_main"
      }
      matcher = typed pb.StringValue {
        value = "fc_keep"
      }
      http_filters {
        filter "old" typed old_alias.Filter {
          envoy_grpc.cluster_name = "c_removed"
          server_listener_name = "edge"
        }
        router {}
      }
    }
  }
}

route_config "rc_main" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match = { exact = "/keep" }
      route {
        cluster = "c_removed"
      }
    }
    route {
      match = { exact = "/become_added" }
      route {
        cluster = "c_added"
      }
    }
    route {
      match = { exact = "/weighted" }
      route {
        weighted_clusters {
          cluster "c_shared" {
            weight = 100
          }
        }
      }
    }
  }
}

cluster "c_shared" {
  type = STATIC
  connect_timeout = $timeout_mod
  circuit_breakers $cb_shared
  ext = typed core.ConfigSource $cb_removed
  undefined_ref = $does_not_exist
  cluster_name = "no_such_cluster"
}

cluster "c_removed" {
  type = STATIC
}

endpoints "c_shared" {
  locality {
    endpoint = "10.0.0.1:80"
  }
}

secret "tls_cert" {
  tls_certificate {
    certificate_chain = file("/etc/cert.pem")
  }
}
`
	right := `
%type_alias {
  core = "envoy.config.core.v3"
  new_alias = "envoy.extensions.new.v3"
  pb = "google.protobuf"
}

%let $cb_shared = {
  default {
    max_connections = 100
  }
}
%let $cb_added = {
  default {
    max_connections = 200
  }
}
%let $timeout_mod = 15s

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain "fc_keep" {
    tls {
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        path_config_source.path = "/new/sds.yaml"
      })
    }
    http_connection_manager {
      rds {
        route_config_name = "rc_main"
      }
      matcher = typed pb.StringValue {
        value = "fc_keep"
      }
      http_filters {
        filter "new" typed new_alias.Filter {
          envoy_grpc.cluster_name = "c_added"
          server_listener_name = "edge"
        }
        router {}
      }
    }
  }
}

route_config "rc_main" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match = { exact = "/keep" }
      route {
        cluster = "c_removed"
      }
    }
    route {
      match = { exact = "/become_added" }
      route {
        cluster = "c_added"
      }
    }
    route {
      match = { exact = "/weighted" }
      route {
        weighted_clusters {
          cluster "c_shared" {
            weight = 100
          }
        }
      }
    }
  }
}

cluster "c_shared" {
  type = STATIC
  connect_timeout = $timeout_mod
  circuit_breakers $cb_shared
  ext = typed core.ConfigSource $cb_added
  undefined_ref = $does_not_exist
  cluster_name = "no_such_cluster"
}

cluster "c_added" {
  type = STATIC
}

endpoints "c_shared" {
  locality {
    endpoint = "10.0.0.1:80"
  }
}

secret "tls_cert" {
  tls_certificate {
    certificate_chain = file("/etc/cert.pem")
  }
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{LeftTitle: "a.ell", RightTitle: "b.ell", ShowLineNumbers: true})
	stats := validateDiffHTMLDocument(t, out)

	// Verify all expected definition targets received backreferences:
	expectedTargets := []string{
		"def-alias-core",
		"def-alias-old_alias",
		"def-alias-new_alias",
		"def-alias-pb",
		"def-let-cb_shared",
		"def-let-cb_removed",
		"def-let-cb_added",
		"def-let-timeout_mod",
		"def-listener-edge",
		"def-filter_chain-fc_keep",
		"def-route_config-rc_main",
		"def-cluster-c_shared",
		"def-cluster-c_removed",
		"def-cluster-c_added",
		"def-secret-tls_cert",
	}
	for _, id := range expectedTargets {
		grp, ok := stats.backrefsJSON[id]
		if !ok || len(grp.Refs) == 0 {
			t.Errorf("expected backreferences for %q, got none", id)
		}
	}

	// Unchanged route -> Removed cluster: data-target-diff="removed" + "Target removed in B"
	if !strings.Contains(out, `data-target="def-cluster-c_removed" data-ref-diff="unchanged" data-target-diff="removed"`) {
		t.Errorf("expected unchanged -> removed cluster link with data-target-diff=removed")
	}
	if !strings.Contains(out, `Target removed in B`) {
		t.Errorf("expected 'Target removed in B' tooltip")
	}

	// Unchanged route -> Added cluster: data-target-diff="added" + "Target added in B"
	if !strings.Contains(out, `data-target="def-cluster-c_added" data-ref-diff="unchanged" data-target-diff="added"`) {
		t.Errorf("expected unchanged -> added cluster link with data-target-diff=added")
	}
	if !strings.Contains(out, `Target added in B`) {
		t.Errorf("expected 'Target added in B' tooltip")
	}

	// Modified sds("tls_cert", typed core.ConfigSource { ... }) keeps trailing `})` on fold-close!
	if !strings.Contains(out, `<span class="tok-punct">}</span><span class="tok-punct">)</span></div>`) {
		t.Errorf("expected trailing ')' passed through onto fold-close of sds(..., typed ... { ... })")
	}

	// Undefined refs must NOT produce broken links (already enforced by validateDiffHTMLDocument)
	if strings.Contains(out, `href="#def-let-does_not_exist"`) || strings.Contains(out, `href="#def-cluster-no_such_cluster"`) {
		t.Errorf("undefined refs must not generate links")
	}
}

func TestDiffHTMLRenderModifiedScalarLetAndTypeAliasSingleIDAndBadge(t *testing.T) {
	left := `
%type_alias {
  core = "envoy.config.core.v3"
}
%let $timeout = 5s
cluster "c" {
  connect_timeout = $timeout
  cfg = typed core.ConfigSource {
    resource_api_version = V3
  }
}
`
	right := `
%type_alias {
  core = "envoy.config.core.v4"
}
%let $timeout = 30s
cluster "c" {
  connect_timeout = $timeout
  cfg = typed core.ConfigSource {
    resource_api_version = V3
  }
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{LeftTitle: "a.ell", RightTitle: "b.ell", ShowLineNumbers: true})
	validateDiffHTMLDocument(t, out)

	// Modified scalar %let $timeout: id="def-let-timeout" on enclosing .diff-node.diff-modified,
	// and inline backref badge spliced ONCE (only on the B line).
	if !strings.Contains(out, `<div class="diff-node diff-modified" id="def-let-timeout" data-def="def-let-timeout" data-diff="modified" data-change-hunk="true">`) {
		t.Errorf("expected id=def-let-timeout on enclosing .diff-node.diff-modified")
	}
	if count := strings.Count(out, `data-backrefs-for="def-let-timeout"`); count != 1 {
		t.Errorf("expected exactly 1 inline backref badge for def-let-timeout, got %d", count)
	}

	// Modified scalar %type_alias core: id="def-alias-core" on enclosing .diff-node.diff-modified,
	// and inline backref badge spliced ONCE (only on the B line).
	if !strings.Contains(out, `<div class="diff-node diff-modified" id="def-alias-core" data-def="def-alias-core" data-diff="modified" data-change-hunk="true">`) {
		t.Errorf("expected id=def-alias-core on enclosing .diff-node.diff-modified")
	}
	if count := strings.Count(out, `data-backrefs-for="def-alias-core"`); count != 1 {
		t.Errorf("expected exactly 1 inline backref badge for def-alias-core, got %d", count)
	}
}

func TestDiffHTMLRenderStructuralEdgeCasesAndXSS(t *testing.T) {
	left := `# Leading <script>alert("left")</script> comment
%type_alias {
  ext = "envoy.extensions.v3"
}
%let $cb1 = {
  default {
    max_connections = 10
  }
}
%let $multi = """
line one
line <script>two</script>
"""
%let $concat = (
  "part1"
  "part2"
)
listener "edge" {
  address = "0.0.0.0:80"
  http_filters {
    filter "f_nonempty" typed ext.V1 {
      a = 1
    }
    filter "f_empty" typed ext.V1 {}
  }
}
cluster "c_bodyref" {
  circuit_breakers $cb1
  inline_cfg = typed ext.V1 {
    x = 1
  }
  routes = [
    { exact = "/ready" },
    { exact = "/keep" }
  ]
  norm_dur = 1m
  norm_bytes = 64KiB
  norm_str = ("foo" "bar")
}
cluster "removed_block" {
  type = STATIC
  connect_timeout = 1s
}
`
	right := `# Leading <script>alert("right")</script> comment
%type_alias {
  ext = "envoy.extensions.v3"
}
%let $cb1 = {
  default {
    max_connections = 10
  }
}
%let $multi = """
line one
line <script>two_changed</script>
"""
%let $concat = (
  "part1"
  "part2_changed"
)
listener "edge" {
  address = "0.0.0.0:80"
  http_filters {
    filter "f_nonempty" typed ext.V2 {
      a = 2
    }
    filter "f_empty" typed ext.V2 {}
  }
}
cluster "c_bodyref" {
  circuit_breakers {
    default {
      max_connections = 99
    }
  }
  inline_cfg = typed ext.V2 {
    x = 1
  }
  routes = [
    { exact = "/readyz" },
    { exact = "/keep" }
  ]
  norm_dur = 60s
  norm_bytes = 65536
  norm_str = "foobar"
}
cluster "added_block" {
  type = STRICT_DNS
  connect_timeout = 2s
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{
		LeftTitle:        `a"><script>alert(1)</script>.ell`,
		RightTitle:       `b</script><img src=x onerror=alert(1)>.ell`,
		ThemeName:        "dark",
		ShowLineNumbers:  true,
		XDSReportSummary: `<script>alert("xds")</script>`,
	})
	validateDiffHTMLDocument(t, out)

	// 1. XSS protection: zero unescaped script/img injection payloads anywhere in output.
	for _, bad := range []string{
		`<script>alert(1)</script>`,
		`<script>alert("left")</script>`,
		`<script>alert("right")</script>`,
		`<script>alert("xds")</script>`,
		`<script>two</script>`,
		`<img src=x onerror=alert(1)>`,
	} {
		if strings.Contains(out, bad) {
			t.Errorf("found unescaped XSS payload %q in rendered HTML", bad)
		}
	}

	// 2. HeaderChanged on non-empty and empty blocks.
	if !strings.Contains(out, `class="diff-line diff-line-removed" data-change-hunk="true"`) {
		t.Errorf("expected HeaderChanged removed header line with data-change-hunk=true")
	}
	if !strings.Contains(out, `class="diff-line fold-head diff-line-added"`) {
		t.Errorf("expected HeaderChanged added fold-head line")
	}

	// 3. Single-line fully-changed ObjectExpr concise rendering (`{ exact = "/ready" },` -> `{ exact = "/readyz" },`).
	if !strings.Contains(out, `&#34;/ready&#34;`) || !strings.Contains(out, `&#34;/readyz&#34;`) {
		t.Errorf("expected /ready and /readyz in rendered output")
	}
	if !strings.Contains(out, `<span class="tok-string">&#34;/ready&#34;</span> <span class="tok-punct">}</span><span class="tok-punct">,</span></div>`) {
		t.Errorf("expected concise single-line removed ObjectExpr with trailing comma for /ready")
	}
	if !strings.Contains(out, `<span class="tok-string">&#34;/readyz&#34;</span> <span class="tok-punct">}</span><span class="tok-punct">,</span></div>`) {
		t.Errorf("expected concise single-line added ObjectExpr with trailing comma for /readyz")
	}

	// Verify data-change-hunk="true" is NOT attached to ancestor Modified container wrappers
	// (which open directly with a context fold-head, unlike wholesale-replaced atomic InlineBlockExprs).
	if regexp.MustCompile(`<div class="diff-node diff-modified"[^>]*data-change-hunk="true"><div class="fold-wrap"[^>]*><div class="diff-line fold-head diff-line-ctx"`).MatchString(out) {
		t.Errorf("Modified container wrapper must NOT carry data-change-hunk=true")
	}

	// 4. Canonical B rendering for Unchanged normalized items (60s, 65536, "foobar" instead of 1m, 64KiB, ("foo" "bar")).
	if !strings.Contains(out, `>60s<`) || !strings.Contains(out, `>65536<`) || !strings.Contains(out, `>&#34;foobar&#34;<`) {
		t.Errorf("expected canonical B tokens (60s, 65536, \"foobar\") for Unchanged normalized attributes")
	}

	// 5. Purely Added / Removed multi-line blocks MUST NOT contain `.diff-unchanged` inside them!
	for _, marker := range []string{`id="def-cluster-removed_block"`, `id="def-cluster-added_block"`} {
		idx := strings.Index(out, marker)
		if idx < 0 {
			t.Fatalf("missing %s", marker)
		}
		// Inspect the enclosing diff-node slice around the block (next 1500 chars covers this 4-line block).
		end := idx + 1200
		if end > len(out) {
			end = len(out)
		}
		// Find the closing of its fold-wrap.
		seg := out[idx:end]
		if closeIdx := strings.Index(seg, `</div></div></div>`); closeIdx > 0 {
			seg = seg[:closeIdx]
		}
		if strings.Contains(seg, `diff-unchanged`) || strings.Contains(seg, `diff-line-ctx`) {
			t.Errorf("purely added/removed block %s must never contain diff-unchanged or diff-line-ctx:\n%s", marker, seg)
		}
	}

	// 6. Multi-line raw string split into separate .diff-line elements.
	if !strings.Contains(out, `>line one</span></div>`) {
		t.Errorf("expected multi-line raw string split onto separate .diff-line rows")
	}

	// 7. Outline canonical category order & diff badges.
	posTypeAlias := strings.Index(out, `outline-heading">%type_alias`)
	posLet := strings.Index(out, `outline-heading">%let`)
	posListener := strings.Index(out, `outline-heading">listener`)
	posCluster := strings.Index(out, `outline-heading">cluster`)
	if !(posTypeAlias > 0 && posTypeAlias < posLet && posLet < posListener && posListener < posCluster) {
		t.Errorf("outline categories out of canonical order: type_alias=%d let=%d listener=%d cluster=%d", posTypeAlias, posLet, posListener, posCluster)
	}
	if !strings.Contains(out, `class="diff-badge diff-badge-del"`) || !strings.Contains(out, `class="diff-badge diff-badge-add"`) || !strings.Contains(out, `class="diff-badge diff-badge-mod"`) {
		t.Errorf("expected -, +, ~ diff badges in outline")
	}
}

func TestDiffHTMLRenderListenerBodyRefTransitionAndModifiedStringValue(t *testing.T) {
	left := `
%type_alias {
  pb = "google.protobuf"
}
%let $old_listener = {
  address = "0.0.0.0:80"
}
listener "edge" $old_listener
listener "fc_mod" {
  filter_chain "fc_a" {
    tcp_proxy { cluster = "c1" }
  }
  filter_chain "fc_b" {
    tcp_proxy { cluster = "c1" }
  }
  matcher = typed pb.StringValue {
    value = "fc_a"
  }
}
cluster "c1" { type = STATIC }
`
	right := `
%type_alias {
  pb = "google.protobuf"
}
%let $old_listener = {
  address = "0.0.0.0:80"
}
listener "edge" {
  address = "0.0.0.0:443"
  filter_chain "fc_new" {
    tcp_proxy { cluster = "c1" }
  }
}
listener "fc_mod" {
  filter_chain "fc_a" {
    tcp_proxy { cluster = "c1" }
  }
  filter_chain "fc_b" {
    tcp_proxy { cluster = "c1" }
  }
  matcher = typed pb.StringValue {
    value = "fc_b"
  }
}
cluster "c1" { type = STATIC }
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{LeftTitle: "a.ell", RightTitle: "b.ell", ShowLineNumbers: true})
	stats := validateDiffHTMLDocument(t, out)

	// Listener BodyRef transition: fc_new inside the Added Right body of listener "edge" is indexed & uniquely emitted!
	if stats.ids["def-filter_chain-fc_new"] != 1 {
		t.Errorf("expected def-filter_chain-fc_new emitted once after listener BodyRef transition")
	}
	// Modified StringValue InlineBlockExpr: BOTH removed "fc_a" and added "fc_b" resolve to their filter_chain defs!
	if len(stats.backrefsJSON["def-filter_chain-fc_a"].Refs) != 1 {
		t.Errorf("expected removed backref to def-filter_chain-fc_a, got %+v", stats.backrefsJSON["def-filter_chain-fc_a"])
	}
	if len(stats.backrefsJSON["def-filter_chain-fc_b"].Refs) != 1 {
		t.Errorf("expected added backref to def-filter_chain-fc_b, got %+v", stats.backrefsJSON["def-filter_chain-fc_b"])
	}
}

func TestDiffHTMLRenderProtoDocsSidebar(t *testing.T) {
	left := `
%type_alias {
  buffer = "envoy.extensions.filters.http.buffer.v3"
  csrf   = "envoy.extensions.filters.http.csrf.v3"
}

%let $cb = {
  default {
    max_connections = 1024
  }
}

listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      stream_idle_timeout = 30s
      http_filters {
        filter "envoy.filters.http.buffer" typed buffer.Buffer {
          max_request_bytes = 1MiB
        }
        filter "envoy.filters.http.csrf" typed csrf.CsrfPolicy {
          filter_enabled.default_value.numerator = 100
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STRICT_DNS
  connect_timeout = 2s
  lb_policy = ROUND_ROBIN
  circuit_breakers $cb
}
`
	right := `
%type_alias {
  buffer    = "envoy.extensions.filters.http.buffer.v3"
  ratelimit = "envoy.extensions.filters.http.ratelimit.v3"
}

%let $cb = {
  default {
    max_connections = 2048
  }
}

listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      stream_idle_timeout = 60s
      http_filters {
        filter "envoy.filters.http.buffer" typed buffer.Buffer {
          max_request_bytes = 2MiB
        }
        filter "envoy.filters.http.ratelimit" typed ratelimit.RateLimit {
          domain = "prod"
          timeout = 250ms
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STRICT_DNS
  connect_timeout = 5s
  lb_policy = LEAST_REQUEST
  circuit_breakers $cb
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{
		LeftTitle:       "a.ell",
		RightTitle:      "b.ell",
		ThemeName:       "dark",
		ShowLineNumbers: true,
	})
	validateDiffHTMLDocument(t, out)

	for _, want := range []string{
		`id="btn-proto-docs"`,
		`id="doc-drawer"`,
		`id="btn-doc-back"`,
		`id="btn-doc-index"`,
		`id="btn-doc-close"`,
		`id="doc-drawer-body"`,
		`id="ell-protodocs"`,
		`data-doc-fields-toggle`,
		`data-doc-type="envoy.config.listener.v3.Listener" data-doc-present="address,filter_chains"`,
		`data-doc-type="envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager" data-doc-field="stream_idle_timeout"`,
		`data-doc-type="envoy.extensions.filters.http.buffer.v3.Buffer"`,
		`data-doc-type="envoy.extensions.filters.http.csrf.v3.CsrfPolicy"`,
		`data-doc-type="envoy.extensions.filters.http.ratelimit.v3.RateLimit"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster" data-doc-field="connect_timeout"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster.DiscoveryType" data-doc-enum-val="STRICT_DNS"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster.LbPolicy" data-doc-enum-val="ROUND_ROBIN"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster.LbPolicy" data-doc-enum-val="LEAST_REQUEST"`,
		`data-doc-type="envoy.config.cluster.v3.CircuitBreakers.Thresholds" data-doc-field="max_connections"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff HTML missing proto doc element/annotation %q", want)
		}
	}

	pruned := extractProtoDocsPayload(t, out)
	full, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("protodocs.Bundled: %v", err)
	}
	if len(pruned.Messages) >= len(full.Messages) {
		t.Errorf("expected pruned #ell-protodocs (%d msgs) smaller than full bundle (%d msgs)", len(pruned.Messages), len(full.Messages))
	}
	for _, wantMsg := range []string{
		"envoy.config.listener.v3.Listener",
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
		"envoy.extensions.filters.http.buffer.v3.Buffer",
		"envoy.extensions.filters.http.csrf.v3.CsrfPolicy",
		"envoy.extensions.filters.http.ratelimit.v3.RateLimit",
		"envoy.config.cluster.v3.Cluster",
		"envoy.config.cluster.v3.CircuitBreakers.Thresholds",
	} {
		if pruned.Messages[wantMsg] == nil {
			t.Errorf("pruned #ell-protodocs missing referenced message %q", wantMsg)
		}
	}
	for _, wantEnum := range []string{
		"envoy.config.cluster.v3.Cluster.DiscoveryType",
		"envoy.config.cluster.v3.Cluster.LbPolicy",
	} {
		if pruned.Enums[wantEnum] == nil {
			t.Errorf("pruned #ell-protodocs missing referenced enum %q", wantEnum)
		}
	}
}

func TestDiffHTMLRenderCollapsedFoldDiffKinds(t *testing.T) {
	left := `
cluster "unchanged_tricky" {
  type = STATIC
  # Ensure literal text mentioning diff-line-added does not falsely tag unchanged fold.
  alt_stat_name = "diff-line-added diff-line-removed"
}
cluster "add_only" {
  type = STATIC
}
cluster "del_only" {
  type = STATIC
  connect_timeout = 2s
}
cluster "mixed_mod" {
  type = STATIC
  connect_timeout = 2s
}
cluster "removed_whole" {
  type = STATIC
}
`
	right := `
cluster "unchanged_tricky" {
  type = STATIC
  alt_stat_name = "diff-line-added diff-line-removed"
}
cluster "add_only" {
  type = STATIC
  connect_timeout = 5s
}
cluster "del_only" {
  type = STATIC
}
cluster "mixed_mod" {
  type = STATIC
  connect_timeout = 5s
}
cluster "added_whole" {
  type = STATIC
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{
		LeftTitle:       "a.ell",
		RightTitle:      "b.ell",
		ThemeName:       "dark",
		ShowLineNumbers: true,
	})
	validateDiffHTMLDocument(t, out)

	// Verify CSS defines purple mixed variables and collapsed-line diff styling.
	for _, want := range []string{
		`--diff-mix-bg:`,
		`--diff-mix-border:`,
		`--diff-mix-fg:`,
		`--diff-mix-gutter:`,
		`.fold-wrap.collapsed[data-fold-diff="added"] > .fold-head`,
		`.fold-wrap.collapsed[data-fold-diff="removed"] > .fold-head`,
		`.fold-wrap.collapsed[data-fold-diff="mixed"] > .fold-head`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff HTML missing collapsed fold CSS %q", want)
		}
	}

	// Verify exact data-fold-diff attribute on each cluster's fold-wrap.
	checkFoldDiff := func(clusterName, wantAttr string) {
		t.Helper()
		needle := `id="def-cluster-` + clusterName + `"`
		idx := strings.Index(out, needle)
		if idx < 0 {
			t.Fatalf("missing anchor %q in HTML", needle)
		}
		// Find the nearest preceding `<div class="fold-wrap"` before the cluster anchor.
		prefix := out[:idx]
		fwIdx := strings.LastIndex(prefix, `<div class="fold-wrap"`)
		if fwIdx < 0 {
			t.Fatalf("missing fold-wrap before %q", needle)
		}
		fwEnd := strings.IndexByte(prefix[fwIdx:], '>')
		tag := prefix[fwIdx : fwIdx+fwEnd+1]
		if wantAttr == "" {
			if strings.Contains(tag, `data-fold-diff=`) {
				t.Errorf("cluster %q fold-wrap should not have data-fold-diff, got %s", clusterName, tag)
			}
		} else {
			want := `data-fold-diff="` + wantAttr + `"`
			if !strings.Contains(tag, want) {
				t.Errorf("cluster %q fold-wrap = %s, want %s", clusterName, tag, want)
			}
		}
	}

	checkFoldDiff("unchanged_tricky", "")
	checkFoldDiff("add_only", "added")
	checkFoldDiff("del_only", "removed")
	checkFoldDiff("mixed_mod", "mixed")
	checkFoldDiff("removed_whole", "removed")
	checkFoldDiff("added_whole", "added")
}

func TestDiffHTMLRenderLanguageConstructDocs(t *testing.T) {
	left := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
  sfs  = "envoy.extensions.filters.http.set_filter_state.v3"
}

%let $cb = {
  default {
    max_connections = 512
  }
}

listener "edge" {
  filter_chain {
    tls {
      certificate_sds = sds("cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds-old.yaml"
      })
    }
    http_connection_manager {
      http_filters {
        filter "envoy.filters.http.set_filter_state" typed sfs.Config {}
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  circuit_breakers $cb
  raw {
    alt_stat_name = "old"
  }
}
`
	right := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
  sfs  = "envoy.extensions.filters.http.set_filter_state.v3"
}

%let $cb = {
  default {
    max_connections = 1024
  }
}

listener "edge" {
  filter_chain {
    tls {
      certificate_sds = sds("cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds-new.yaml"
      })
    }
    http_connection_manager {
      http_filters {
        filter "envoy.filters.http.set_filter_state" typed sfs.Config {}
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  circuit_breakers $cb
  raw {
    alt_stat_name = "new"
  }
}
`
	diff := parseAndDiff(t, left, right)
	out := RenderDiff(diff, DiffOptions{
		LeftTitle:       "a.ell",
		RightTitle:      "b.ell",
		ThemeName:       "dark",
		ShowLineNumbers: true,
	})
	validateDiffHTMLDocument(t, out)

	for _, want := range []string{
		`data-doc-lang="%type_alias"`,
		`data-doc-lang="%let"`,
		`data-doc-lang="envoy_api"`,
		`data-doc-lang="typed"`,
		`data-doc-lang="raw"`,
		`data-doc-lang="sds"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff HTML missing expected language doc annotation %q", want)
		}
	}

	pruned := extractProtoDocsPayload(t, out)
	for _, wantLang := range []string{"%type_alias", "%let", "envoy_api", "typed", "raw", "sds"} {
		if pruned.Language[wantLang] == nil || pruned.Language[wantLang].Doc == "" {
			t.Errorf("diff HTML #ell-protodocs JSON missing language doc %q", wantLang)
		}
	}
	if pruned.Language["any_raw"] != nil {
		t.Error("unused language construct any_raw should be pruned from diff HTML JSON")
	}
}
