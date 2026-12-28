// ortoo is a read-only MCP server that answers how Crossplane managed
// resources get their identity: external names, cloud IDs, and wedge risk.
package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
)

//go:embed data/*.json
var dataFS embed.FS

type issue struct {
	URL     string `json:"url"`
	State   string `json:"state"`
	FixedIn string `json:"fixedIn,omitempty"`
	Note    string `json:"note"`
}

type kindRef struct {
	Group    string   `json:"group"`
	Kind     string   `json:"kind"`
	Versions []string `json:"versions"`
}

type observeField struct {
	Field     string `json:"field"`
	Terraform string `json:"terraform"`
}

type record struct {
	Provider          string         `json:"provider"`
	ProviderVersion   string         `json:"providerVersion"`
	TerraformType     string         `json:"terraformType"`
	UpstreamFunc      string         `json:"upstreamFunc"`
	UpstreamArgs      []string       `json:"upstreamArgs"`
	Identity          string         `json:"identity"`
	BaseClass         string         `json:"baseClass,omitempty"`
	ExternalNameIs    string         `json:"externalNameIs"`
	IDTemplate        string         `json:"idTemplate"`
	ExternalNameFrom  string         `json:"externalNameFrom"`
	ObserveFields     []observeField `json:"observeFields,omitempty"`
	Pinnable          bool           `json:"pinnable"`
	WedgeRisk         string         `json:"wedgeRisk"`
	WedgeReason       string         `json:"wedgeReason"`
	Overrides         []string       `json:"overrides,omitempty"`
	OverriddenIn      string         `json:"overriddenIn,omitempty"`
	KnownIssues       []issue        `json:"knownIssues,omitempty"`
	TemplateProblems  []string       `json:"templateProblems,omitempty"`
	CloudResourceType string         `json:"cloudResourceType"`
	Cluster           *kindRef       `json:"cluster,omitempty"`
	Namespaced        *kindRef       `json:"namespaced,omitempty"`
}

var records []record

// version is set by the release build; "go install" builds carry it in the build info.
var version string

func serverVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && strings.HasPrefix(bi.Main.Version, "v") {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

func init() {
	entries, err := dataFS.ReadDir("data")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		b, err := dataFS.ReadFile("data/" + e.Name())
		if err != nil {
			panic(err)
		}
		var rs []record
		if err := json.Unmarshal(b, &rs); err != nil {
			panic(fmt.Sprintf("data/%s: %v", e.Name(), err))
		}
		records = append(records, rs...)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].TerraformType < records[j].TerraformType })
}

// JSON-RPC plumbing.

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func send(w io.Writer, id json.RawMessage, result any, e *rpcError) {
	m := map[string]any{"jsonrpc": "2.0", "id": id}
	if e != nil {
		m["error"] = e
	} else {
		m["result"] = result
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	w.Write(append(b, '\n'))
}

func serve(r io.Reader, w io.Writer) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		handle(line, w)
	}
}

func handle(line string, w io.Writer) {
	var req rpcRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		send(w, nil, nil, &rpcError{Code: -32700, Message: "parse error: invalid JSON"})
		return
	}
	if req.ID == nil {
		return // notification: no response
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		send(w, req.ID, initializeResult(p.ProtocolVersion), nil)
	case "ping":
		send(w, req.ID, map[string]any{}, nil)
	case "tools/list":
		send(w, req.ID, map[string]any{"tools": tools}, nil)
	case "tools/call":
		handleToolCall(req.Params, req.ID, w)
	case "resources/list":
		send(w, req.ID, map[string]any{"resources": resources}, nil)
	case "resources/templates/list":
		send(w, req.ID, map[string]any{"resourceTemplates": resourceTemplates}, nil)
	case "resources/read":
		handleResourceRead(req.Params, req.ID, w)
	case "prompts/list":
		send(w, req.ID, map[string]any{"prompts": prompts}, nil)
	case "prompts/get":
		handlePromptGet(req.Params, req.ID, w)
	default:
		send(w, req.ID, nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method})
	}
}

var knownProtocols = map[string]bool{"2025-06-18": true, "2025-03-26": true, "2024-11-05": true}

func initializeResult(pv string) map[string]any {
	if !knownProtocols[pv] {
		pv = "2025-06-18"
	}
	return map[string]any{
		"protocolVersion": pv,
		"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
		"serverInfo":      map[string]any{"name": "ortoo", "version": serverVersion()},
		"instructions":    "ortoo answers how Crossplane managed resources get their identity: external names, cloud IDs, pinnability, and wedge risk for Crossplane for Terraform (upjet) kinds.",
	}
}

func schema(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

var tools = []any{
	map[string]any{
		"name":        "explain_kind",
		"description": "Explain the identity of a Crossplane kind: external name, cloud ID template, pinnability, wedge risk, known issues, upstream rule, and one advice line.",
		"inputSchema": schema(map[string]any{
			"query": strProp("A Crossplane kind (case-insensitive), group/Kind, or a Terraform type."),
		}, "query"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	map[string]any{
		"name":        "terraform_to_crossplane",
		"description": "Map a Terraform resource type to its cluster and namespaced Crossplane kinds and print a minimal Observe-only import manifest.",
		"inputSchema": schema(map[string]any{
			"terraform_type": strProp("A Terraform resource type, e.g. azurerm_storage_account."),
		}, "terraform_type"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	map[string]any{
		"name":        "cloud_id_to_kind",
		"description": "Map a cloud resource ID to the Crossplane kinds whose ID template or ARM resource type matches it, most specific first.",
		"inputSchema": schema(map[string]any{
			"id": strProp("A cloud resource ID (Azure ARM, AWS ARN, or GCP path)."),
		}, "id"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	map[string]any{
		"name":        "list_wedge_risk",
		"description": "List kinds whose wedge risk is high (the cloud assigns the ID and the provider may lose it), capped at 200.",
		"inputSchema": schema(map[string]any{
			"provider": map[string]any{"type": "string", "enum": []string{"azure", "aws", "gcp"}, "description": "Upjet provider to filter by."},
			"group":    strProp("Optional API group to filter by, e.g. network.azure.upbound.io."),
		}, "provider"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
}

func handleToolCall(params json.RawMessage, id json.RawMessage, w io.Writer) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	json.Unmarshal(params, &p)
	text, e := callTool(p.Name, p.Arguments)
	if e != nil {
		send(w, id, nil, &rpcError{Code: -32602, Message: e.Error()})
		return
	}
	send(w, id, map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": false,
	}, nil)
}

func callTool(name string, args map[string]any) (string, error) {
	arg := func(key string) (string, error) {
		v, ok := args[key].(string)
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			return "", fmt.Errorf("missing or invalid %q argument", key)
		}
		return v, nil
	}
	switch name {
	case "explain_kind":
		q, err := arg("query")
		if err != nil {
			return "", err
		}
		return explainKind(q), nil
	case "terraform_to_crossplane":
		t, err := arg("terraform_type")
		if err != nil {
			return "", err
		}
		return terraformToCrossplane(t)
	case "cloud_id_to_kind":
		i, err := arg("id")
		if err != nil {
			return "", err
		}
		return cloudIDToKind(i), nil
	case "list_wedge_risk":
		prov, err := arg("provider")
		if err != nil {
			return "", err
		}
		if prov != "azure" && prov != "aws" && prov != "gcp" {
			return "", fmt.Errorf("provider must be one of azure, aws, gcp")
		}
		group, _ := args["group"].(string)
		return listWedgeRisk(prov, strings.TrimSpace(group)), nil
	}
	return "", fmt.Errorf("unknown tool: %s", name)
}

// Resources: the same answers as the tools, for clients that attach context by URI.

const (
	datasetURI = "ortoo://dataset"
	kindURI    = "ortoo://kind/"
)

var resources = []any{
	map[string]any{
		"uri":         datasetURI,
		"name":        "dataset",
		"description": "Provider versions and the number of resource types in the embedded dataset.",
		"mimeType":    "text/plain",
	},
}

var resourceTemplates = []any{
	map[string]any{
		"uriTemplate": kindURI + "{terraform_type}",
		"name":        "kind",
		"description": "The identity rules of one resource type, e.g. ortoo://kind/azurerm_storage_account.",
		"mimeType":    "text/plain",
	},
}

func handleResourceRead(params json.RawMessage, id json.RawMessage, w io.Writer) {
	var p struct {
		URI string `json:"uri"`
	}
	json.Unmarshal(params, &p)
	text, ok := readResource(p.URI)
	if !ok {
		send(w, id, nil, &rpcError{Code: -32002, Message: "resource not found: " + p.URI})
		return
	}
	send(w, id, map[string]any{
		"contents": []any{map[string]any{"uri": p.URI, "mimeType": "text/plain", "text": text}},
	}, nil)
}

func readResource(uri string) (string, bool) {
	if uri == datasetURI {
		return datasetSummary(), true
	}
	tf, ok := strings.CutPrefix(uri, kindURI)
	if !ok {
		return "", false
	}
	for _, r := range records {
		if r.TerraformType == tf {
			return explainKind(tf), true
		}
	}
	return "", false
}

func datasetSummary() string {
	count := map[string]int{}
	for _, r := range records {
		count[r.Provider+" "+r.ProviderVersion]++
	}
	lines := make([]string, 0, len(count))
	for k, n := range count {
		lines = append(lines, fmt.Sprintf("%s: %d resource types\n", k, n))
	}
	sort.Strings(lines)
	return strings.Join(lines, "")
}

// Prompts: ready-made questions that a person picks in their client.

type promptArg struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type prompt struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Arguments   []promptArg `json:"arguments"`
	text        string      // %s is the value of the only argument
}

var prompts = []prompt{
	{
		Name:        "import_resource",
		Description: "Write an Observe-only Crossplane manifest for a cloud resource that already exists.",
		Arguments:   []promptArg{{"id", "The cloud ID: an Azure resource ID, an AWS ARN or a GCP path.", true}},
		text: `Write a Crossplane manifest that imports this existing cloud resource:

%s

1. Call cloud_id_to_kind with the ID. If several kinds match, ask me which one it is.
2. Call terraform_to_crossplane with the Terraform type of that kind.
3. Fill in the external-name and the fields from the ID. List every value the ID does not contain; do not guess it.
4. Keep managementPolicies on Observe, so Crossplane only reads the resource.`,
	},
	{
		Name:        "review_composition",
		Description: "Check a Composition for external-name mistakes that get resources stuck or duplicated.",
		Arguments:   []promptArg{{"composition", "The YAML of the Composition.", true}},
		text: `Check the external names in this Crossplane Composition:

%s

1. Call explain_kind with group/Kind for every managed resource in it.
2. Say per resource whether crossplane.io/external-name is set and whether its value has the form that explain_kind describes.
3. If a resource can be pinned and is not, propose a value that comes from the claim, so a rebuilt cluster finds the same resource again.
4. If the cloud assigns the ID, say so and do not propose a made-up name.
5. Say which resources you could not check. Do not change anything else.`,
	},
}

func handlePromptGet(params json.RawMessage, id json.RawMessage, w io.Writer) {
	var p struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	json.Unmarshal(params, &p)
	for _, pr := range prompts {
		if pr.Name != p.Name {
			continue
		}
		arg := pr.Arguments[0].Name
		v := strings.TrimSpace(p.Arguments[arg])
		if v == "" {
			send(w, id, nil, &rpcError{Code: -32602, Message: fmt.Sprintf("missing or invalid %q argument", arg)})
			return
		}
		send(w, id, map[string]any{
			"description": pr.Description,
			"messages": []any{map[string]any{
				"role":    "user",
				"content": map[string]any{"type": "text", "text": fmt.Sprintf(pr.text, v)},
			}},
		}, nil)
		return
	}
	send(w, id, nil, &rpcError{Code: -32602, Message: "unknown prompt: " + p.Name})
}

// Shared answer helpers.

func kindLabel(r record) string {
	kind, group := r.TerraformType, ""
	switch {
	case r.Cluster != nil:
		group, kind = r.Cluster.Group, r.Cluster.Kind
	case r.Namespaced != nil:
		group, kind = r.Namespaced.Group, r.Namespaced.Kind
	}
	if group != "" {
		kind = group + "/" + kind
	}
	return kind + " (" + r.TerraformType + ")"
}

func advice(r record) string {
	switch {
	case r.Identity == "provider-generated" && r.Provider == "provider-upjet-azure":
		return "Pin only the full ARM ID (/subscriptions/...), never a bare name; if the provider loses the ID, find it in Azure and set it."
	case r.Identity == "provider-generated":
		return "Do not pin; if the provider loses the ID, find it in the cloud and set it."
	case r.Pinnable:
		return "Pin external-name in the composition from the same field that sets the name."
	default:
		return "Check the upstream rule before pinning."
	}
}

func upstreamRule(r record) string {
	if r.UpstreamFunc == "" {
		return "none recorded"
	}
	if len(r.UpstreamArgs) == 0 {
		return r.UpstreamFunc
	}
	quoted := make([]string, len(r.UpstreamArgs))
	for i, a := range r.UpstreamArgs {
		quoted[i] = strconv.Quote(a)
	}
	return r.UpstreamFunc + "(" + strings.Join(quoted, ", ") + ")"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func jsonBlock(b *strings.Builder, v any) {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	b.WriteString("\n```json\n")
	b.Write(out)
	b.WriteString("\n```\n")
}

// Tool 1: explain_kind.

func matchQuery(r record, q string) bool {
	if q == "" {
		return false
	}
	if strings.EqualFold(r.TerraformType, q) {
		return true
	}
	for _, k := range []*kindRef{r.Cluster, r.Namespaced} {
		if k == nil {
			continue
		}
		if strings.EqualFold(k.Kind, q) || strings.EqualFold(k.Group+"/"+k.Kind, q) {
			return true
		}
	}
	return false
}

func nearKinds(q string, n int) []record {
	var out []record
	for _, r := range records {
		low := strings.ToLower(r.TerraformType)
		for _, k := range []*kindRef{r.Cluster, r.Namespaced} {
			if k != nil {
				low += " " + strings.ToLower(k.Kind) + " " + strings.ToLower(k.Group)
			}
		}
		if strings.Contains(low, q) {
			out = append(out, r)
			if len(out) == n {
				break
			}
		}
	}
	return out
}

func explainKind(query string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	var matches []record
	for _, r := range records {
		if matchQuery(r, q) {
			matches = append(matches, r)
		}
	}
	var b strings.Builder
	switch {
	case len(matches) == 1:
		r := matches[0]
		fmt.Fprintf(&b, "%s\n", kindLabel(r))
		fmt.Fprintf(&b, "Identity: %s\n", r.Identity)
		if r.BaseClass != "" {
			fmt.Fprintf(&b, "Base class: %s\n", r.BaseClass)
		}
		fmt.Fprintf(&b, "External name: %s\n", orDash(r.ExternalNameIs))
		fmt.Fprintf(&b, "Pinnable: %t\n", r.Pinnable)
		if r.IDTemplate != "" {
			fmt.Fprintf(&b, "Cloud ID template: %s\n", r.IDTemplate)
		} else {
			b.WriteString("Cloud ID template: none; the provider builds the ID itself\n")
		}
		for _, p := range r.TemplateProblems {
			fmt.Fprintf(&b, "Template problem upstream: %s\n", p)
		}
		fmt.Fprintf(&b, "Wedge risk: %s\n", r.WedgeRisk)
		if r.WedgeReason != "" {
			fmt.Fprintf(&b, "Wedge reason: %s\n", r.WedgeReason)
		}
		if len(r.KnownIssues) > 0 {
			b.WriteString("Known issues:\n")
			for _, i := range r.KnownIssues {
				fix := ""
				if i.FixedIn != "" {
					fix = ", fixed in " + i.FixedIn
				}
				fmt.Fprintf(&b, "  - %s (%s%s): %s\n", i.URL, i.State, fix, i.Note)
			}
		}
		fmt.Fprintf(&b, "Upstream rule: %s\n", upstreamRule(r))
		fmt.Fprintf(&b, "Advice: %s\n", advice(r))
	case len(matches) > 1:
		fmt.Fprintf(&b, "%d kinds match %q; please narrow down with group/Kind or a Terraform type:\n", len(matches), query)
		for _, r := range matches {
			fmt.Fprintf(&b, "  %s\n", kindLabel(r))
		}
	default:
		fmt.Fprintf(&b, "No record matches %q.\n", query)
		if near := nearKinds(q, 5); len(near) > 0 {
			b.WriteString("Closest kinds:\n")
			for _, r := range near {
				fmt.Fprintf(&b, "  %s\n", kindLabel(r))
			}
		}
	}
	jsonBlock(&b, matches)
	return b.String()
}

// Tool 2: terraform_to_crossplane.

var verRe = regexp.MustCompile(`^v(\d+)(alpha|beta)?(\d*)$`)

func cmpVersion(a, b string) int {
	ma, mb := verRe.FindStringSubmatch(a), verRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return strings.Compare(a, b)
	}
	na, _ := strconv.Atoi(ma[1])
	nb, _ := strconv.Atoi(mb[1])
	if na != nb {
		if na < nb {
			return -1
		}
		return 1
	}
	rank := func(s string) int { // alpha < beta < released
		switch s {
		case "alpha":
			return 0
		case "beta":
			return 1
		}
		return 2
	}
	if ra, rb := rank(ma[2]), rank(mb[2]); ra != rb {
		if ra < rb {
			return -1
		}
		return 1
	}
	xi, _ := strconv.Atoi(orZero(ma[3]))
	yi, _ := strconv.Atoi(orZero(mb[3]))
	if xi != yi {
		if xi < yi {
			return -1
		}
		return 1
	}
	return 0
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func highestVersion(versions []string) string {
	if len(versions) == 0 {
		return ""
	}
	best := versions[0]
	for _, v := range versions[1:] {
		if cmpVersion(v, best) > 0 {
			best = v
		}
	}
	return best
}

func placeholder(r record) string {
	switch r.Identity {
	case "provider-generated":
		return "<cloud ID, look it up>"
	case "custom", "computed":
		return "<see upstream rule>"
	case "name":
		return "<name>"
	}
	if r.ExternalNameIs == "" || r.ExternalNameIs == "name" {
		return "<name>"
	}
	return "<" + r.ExternalNameIs + ">"
}

// forProvider lists the fields that identify an existing resource.
func forProvider(r record) string {
	if len(r.ObserveFields) == 0 {
		return "  forProvider: {}\n"
	}
	out := "  forProvider: # leave out what the resource doesn't use\n"
	for _, f := range r.ObserveFields {
		out += fmt.Sprintf("    %s: <%s>\n", f.Field, f.Terraform)
	}
	return out
}

// nameFromState puts the dataset's externalNameFrom into words.
func nameFromState(r record) string {
	from := r.ExternalNameFrom
	switch {
	case from == "id":
		return "the id attribute"
	case from == "template":
		return "the {name} part of the id attribute, which looks like " + r.IDTemplate
	case from == "id:last:1":
		return "the last part of the id attribute, after the last slash"
	case strings.HasPrefix(from, "id:last:"):
		return "the last " + strings.TrimPrefix(from, "id:last:") + " parts of the id attribute, with the slash between them"
	case strings.HasPrefix(from, "id:trim:"):
		return "the id attribute without " + strings.TrimPrefix(from, "id:trim:")
	case strings.HasPrefix(from, "attributes:"):
		return "these attributes, joined with a slash, empty ones left out: " + strings.ReplaceAll(strings.TrimPrefix(from, "attributes:"), ",", ", ")
	}
	return ""
}

func terraformToCrossplane(tfType string) (string, error) {
	var found *record
	for i := range records {
		if strings.EqualFold(records[i].TerraformType, tfType) {
			found = &records[i]
			break
		}
	}
	if found == nil {
		return "", fmt.Errorf("unknown terraform type: %s", tfType)
	}
	r := *found
	var b strings.Builder
	fmt.Fprintf(&b, "Terraform type: %s (%s %s)\n", r.TerraformType, r.Provider, r.ProviderVersion)
	if r.Cluster != nil {
		fmt.Fprintf(&b, "cluster kind:    %s/%s %s\n", r.Cluster.Group, highestVersion(r.Cluster.Versions), r.Cluster.Kind)
	}
	if r.Namespaced != nil {
		fmt.Fprintf(&b, "namespaced kind: %s/%s %s\n", r.Namespaced.Group, highestVersion(r.Namespaced.Versions), r.Namespaced.Kind)
	}
	kr := r.Cluster
	if kr == nil {
		kr = r.Namespaced
	}
	if kr != nil {
		fmt.Fprintf(&b, "\nMinimal Observe-only import manifest:\n\n```yaml\n")
		fmt.Fprintf(&b, "apiVersion: %s/%s\n", kr.Group, highestVersion(kr.Versions))
		fmt.Fprintf(&b, "kind: %s\n", kr.Kind)
		fmt.Fprintf(&b, "metadata:\n  name: <name>\n  annotations:\n    crossplane.io/external-name: %s\n", placeholder(r))
		fmt.Fprintf(&b, "spec:\n  managementPolicies: [\"Observe\"]\n%s```\n", forProvider(r))
		if how := nameFromState(r); how != "" {
			fmt.Fprintf(&b, "\nIn a Terraform state, the external-name is %s.\n", how)
		}
	}
	if r.Identity == "templated" && r.IDTemplate != "" {
		fmt.Fprintf(&b, "\nThe provider builds the full ID from: %s\n", r.IDTemplate)
	}
	jsonBlock(&b, []record{r})
	return b.String(), nil
}

// Tool 3: cloud_id_to_kind.

type idPattern struct {
	re   *regexp.Regexp
	spec int // length of literal template text; more is more specific
	rec  record
}

var idPatterns []idPattern

func init() {
	for _, r := range records {
		if r.IDTemplate == "" {
			continue
		}
		ph := "[^/]+"
		if strings.HasPrefix(r.IDTemplate, "arn:") {
			ph = "[^:/]+"
		}
		var sb strings.Builder
		sb.WriteString("(?i)^")
		t, spec := r.IDTemplate, 0
		for {
			i := strings.IndexByte(t, '{')
			if i < 0 {
				sb.WriteString(regexp.QuoteMeta(t))
				spec += len(t)
				break
			}
			sb.WriteString(regexp.QuoteMeta(t[:i]))
			spec += i
			j := strings.IndexByte(t[i:], '}')
			if j < 0 { // malformed template: treat the rest as literal
				sb.WriteString(regexp.QuoteMeta(t[i:]))
				spec += len(t) - i
				break
			}
			t = t[i+j+1:]
			sb.WriteString(ph)
		}
		sb.WriteString("$")
		if re, err := regexp.Compile(sb.String()); err == nil {
			idPatterns = append(idPatterns, idPattern{re, spec, r})
		}
	}
	sort.Slice(idPatterns, func(i, j int) bool { return idPatterns[i].spec > idPatterns[j].spec })
}

func armFallback(id string) []record {
	low := strings.ToLower(id)
	i := strings.Index(low, "/providers/")
	if i < 0 {
		return nil
	}
	after := low[i+len("/providers/"):]
	var out []record
	for _, r := range records {
		if r.CloudResourceType != "" && strings.HasPrefix(after, strings.ToLower(r.CloudResourceType)+"/") {
			out = append(out, r)
		}
	}
	return out
}

func cloudIDToKind(id string) string {
	id = strings.TrimSpace(id)
	var matches []record
	for _, p := range idPatterns {
		if p.re.MatchString(id) {
			matches = append(matches, p.rec)
		}
	}
	viaARM := false
	if len(matches) == 0 && strings.HasPrefix(strings.ToLower(id), "/subscriptions/") {
		matches = armFallback(id)
		viaARM = true
	}
	var b strings.Builder
	if len(matches) == 0 {
		b.WriteString("No record matches this ID.\n")
		b.WriteString("Provider-generated kinds have no ID template; look the ID up in the cloud and set it as the external name.\n")
	} else {
		if viaARM {
			b.WriteString("No ID template matched; matched by ARM resource type instead:\n")
		} else {
			fmt.Fprintf(&b, "%d record(s) match this ID, most specific first:\n", len(matches))
		}
		for _, r := range matches {
			fmt.Fprintf(&b, "  %s\n", kindLabel(r))
		}
	}
	jsonBlock(&b, matches)
	return b.String()
}

// Tool 4: list_wedge_risk.

func listWedgeRisk(provider, group string) string {
	prov := "provider-upjet-" + provider
	var matches []record
	for _, r := range records {
		if r.WedgeRisk != "high" || r.Provider != prov {
			continue
		}
		if group != "" {
			g := strings.ToLower(group)
			// accept "storage" as well as "storage.gcp.upbound.io"
			in := func(k *kindRef) bool { return k != nil && (k.Group == g || strings.HasPrefix(k.Group, g+".")) }
			ok := in(r.Cluster) || in(r.Namespaced)
			if !ok {
				continue
			}
		}
		matches = append(matches, r)
	}
	const cap = 200
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s record(s) have high wedge risk (the cloud assigns the ID).\n", len(matches), provider)
	shown := matches
	if len(shown) > cap {
		shown = shown[:cap]
	}
	for _, r := range shown {
		kind := r.TerraformType
		switch {
		case r.Cluster != nil:
			kind = r.Cluster.Kind
		case r.Namespaced != nil:
			kind = r.Namespaced.Kind
		}
		fmt.Fprintf(&b, "%s (%s)\n", kind, r.TerraformType)
	}
	if len(matches) > cap {
		fmt.Fprintf(&b, "(capped at %d of %d)\n", cap, len(matches))
	}
	jsonBlock(&b, shown)
	return b.String()
}

func main() {
	serve(os.Stdin, os.Stdout)
}
