package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func runSession(t *testing.T, input string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	serve(strings.NewReader(input), &out)
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("response is not JSON: %v (%q)", err, line)
		}
		lines = append(lines, m)
	}
	return lines
}

func request(id any, method string, params any) string {
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

func toolCall(id any, tool string, args map[string]any) string {
	return request(id, "tools/call", map[string]any{"name": tool, "arguments": args})
}

func textOf(t *testing.T, line map[string]any) string {
	t.Helper()
	content, ok := line["result"].(map[string]any)["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("line has no text content: %v", line)
	}
	item := content[0].(map[string]any)
	if item["type"] != "text" {
		t.Fatalf("content type is %v, want text", item["type"])
	}
	return item["text"].(string)
}

func TestScriptedSession(t *testing.T) {
	in := request(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"}) +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		request(2, "tools/list", nil) +
		toolCall(3, "explain_kind", map[string]any{"query": "LinuxWebApp"}) +
		toolCall(4, "explain_kind", map[string]any{"query": "LinuxFunctionApp"}) +
		toolCall(5, "explain_kind", map[string]any{"query": "Subnet"}) +
		toolCall(6, "terraform_to_crossplane", map[string]any{"terraform_type": "azurerm_storage_account"}) +
		toolCall(7, "cloud_id_to_kind", map[string]any{"id": "/subscriptions/0000/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/acc1"}) +
		toolCall(8, "cloud_id_to_kind", map[string]any{"id": "arn:aws:ecs:eu-west-1:123456789012:cluster/c1"}) +
		request(9, "bogus/method", nil) +
		"this is not json\n"

	lines := runSession(t, in)

	// 1 init + 1 list + 6 calls + 1 unknown method + 1 parse error;
	// the notification produced no line.
	if len(lines) != 10 {
		t.Fatalf("got %d response lines, want 10 (notification must not be answered)", len(lines))
	}

	// initialize
	res := lines[0]["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" {
		t.Errorf("protocolVersion = %v", res["protocolVersion"])
	}
	if si := res["serverInfo"].(map[string]any); si["name"] != "ortoo" || si["version"] != serverVersion() {
		t.Errorf("serverInfo = %v", si)
	}
	if caps := res["capabilities"].(map[string]any); caps["tools"] == nil {
		t.Errorf("capabilities.tools missing: %v", caps)
	}

	// tools/list: exactly the four tools
	listRes := lines[1]["result"].(map[string]any)
	tools, _ := listRes["tools"].([]any)
	want := []string{"explain_kind", "terraform_to_crossplane", "cloud_id_to_kind", "list_wedge_risk"}
	if len(tools) != len(want) {
		t.Fatalf("got %d tools, want %d", len(tools), len(want))
	}
	for i, tl := range tools {
		tool := tl.(map[string]any)
		if tool["name"] != want[i] {
			t.Errorf("tool %d = %v, want %s", i, tool["name"], want[i])
		}
		if tool["inputSchema"] == nil || tool["description"] == nil {
			t.Errorf("tool %s missing description or inputSchema", want[i])
		}
		if ann := tool["annotations"].(map[string]any); ann["readOnlyHint"] != true {
			t.Errorf("tool %s annotations = %v", want[i], ann)
		}
	}

	// explain_kind: single match, templated
	text := textOf(t, lines[2])
	if !strings.Contains(text, "templated") || !strings.Contains(text, "Microsoft.Web/sites/{name}") {
		t.Errorf("LinuxWebApp answer missing expected text:\n%s", text)
	}

	// explain_kind: provider-generated advice
	text = textOf(t, lines[3])
	if !strings.Contains(text, "provider-generated") || !strings.Contains(text, "Pin only the full ARM ID") {
		t.Errorf("LinuxFunctionApp answer missing expected text:\n%s", text)
	}

	// explain_kind: multiple matches, both providers
	text = textOf(t, lines[4])
	if !strings.Contains(text, "aws_subnet") || !strings.Contains(text, "azurerm_subnet") {
		t.Errorf("Subnet answer missing aws and azure matches:\n%s", text)
	}
	if !strings.Contains(strings.ToLower(text), "narrow") {
		t.Errorf("Subnet answer does not ask to narrow down:\n%s", text)
	}

	// terraform_to_crossplane
	text = textOf(t, lines[5])
	if !strings.Contains(text, "storage.azure.upbound.io/") {
		t.Errorf("storage account answer missing storage.azure.upbound.io/:\n%s", text)
	}
	if !strings.Contains(text, `managementPolicies: ["Observe"]`) {
		t.Errorf("storage account answer missing Observe manifest:\n%s", text)
	}

	// cloud_id_to_kind: ARM id
	text = textOf(t, lines[6])
	if !strings.Contains(text, "azurerm_storage_account") {
		t.Errorf("ARM id answer missing azurerm_storage_account:\n%s", text)
	}

	// cloud_id_to_kind: ARN id
	text = textOf(t, lines[7])
	if !strings.Contains(text, "aws_ecs_cluster") {
		t.Errorf("ARN id answer missing aws_ecs_cluster:\n%s", text)
	}

	// unknown method
	errObj := lines[8]["error"].(map[string]any)
	if errObj["code"].(float64) != -32601 {
		t.Errorf("unknown method code = %v", errObj["code"])
	}

	// malformed JSON: -32700 with id null
	if lines[9]["id"] != nil {
		t.Errorf("malformed line id = %v, want null", lines[9]["id"])
	}
	errObj = lines[9]["error"].(map[string]any)
	if errObj["code"].(float64) != -32700 {
		t.Errorf("malformed line code = %v", errObj["code"])
	}
}

// Fails when the dataset gains a field that record does not read.
func TestDatasetFieldsKnown(t *testing.T) {
	for _, p := range []string{"azure", "aws", "gcp"} {
		b, err := dataFS.ReadFile("data/" + p + ".json")
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var rs []record
		if err := dec.Decode(&rs); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		if len(rs) == 0 {
			t.Errorf("%s: no records", p)
		}
	}
}

func TestTemplateProblemShown(t *testing.T) {
	if got := explainKind("google_spanner_instance"); !strings.Contains(got, "Template problem upstream:") {
		t.Errorf("template problem missing:\n%s", got)
	}
}

func TestPingAndProtocolEcho(t *testing.T) {
	in := request(1, "initialize", map[string]any{"protocolVersion": "2099-01-01"}) +
		request(2, "ping", nil) +
		request(3, "tools/call", map[string]any{"name": "no_such_tool"}) +
		request(4, "tools/call", map[string]any{"name": "explain_kind"})

	lines := runSession(t, in)
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4", len(lines))
	}
	if pv := lines[0]["result"].(map[string]any)["protocolVersion"]; pv != "2025-06-18" {
		t.Errorf("unknown protocolVersion should fall back to 2025-06-18, got %v", pv)
	}
	if lines[1]["result"] == nil {
		t.Error("ping returned no result")
	}
	for _, l := range lines[2:] {
		if e := l["error"].(map[string]any); e["code"].(float64) != -32602 {
			t.Errorf("bad tool call code = %v, want -32602", e["code"])
		}
	}
}

func TestImportManifestHasIdentifyingFields(t *testing.T) {
	for tf, wants := range map[string][]string{
		"azurerm_subnet":           {"    resourceGroupName: <resource_group_name>\n", "    virtualNetworkName: <virtual_network_name>\n", "the {name} part of the id"},
		"azurerm_key_vault_secret": {"    keyVaultId: <key_vault_id>\n", "the last 2 parts of the id"},
		"aws_kms_alias":            {"    region: <region>\n", "without alias/"},
		"aws_iam_role":             {"  forProvider: {}\n", "is the id attribute."},
	} {
		text, err := terraformToCrossplane(tf)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in:\n%s", tf, w, text)
			}
		}
	}
	// Every rule in the dataset must have words.
	for _, r := range records {
		if r.ExternalNameFrom != "" && nameFromState(r) == "" {
			t.Errorf("%s: unknown externalNameFrom %q", r.TerraformType, r.ExternalNameFrom)
		}
	}
}

func TestResources(t *testing.T) {
	read := func(id int, uri string) string {
		return request(id, "resources/read", map[string]any{"uri": uri})
	}
	lines := runSession(t, request(1, "initialize", nil)+
		request(2, "resources/list", nil)+
		request(3, "resources/templates/list", nil)+
		read(4, "ortoo://dataset")+
		read(5, "ortoo://kind/azurerm_storage_account")+
		read(6, "ortoo://kind/no_such_type")+
		read(7, "file:///etc/passwd"))
	caps := lines[0]["result"].(map[string]any)["capabilities"].(map[string]any)
	if caps["resources"] == nil || caps["prompts"] == nil {
		t.Errorf("capabilities = %v", caps)
	}
	if l := lines[1]["result"].(map[string]any)["resources"].([]any); len(l) != 1 {
		t.Errorf("resources = %v", l)
	}
	if l := lines[2]["result"].(map[string]any)["resourceTemplates"].([]any); len(l) != 1 {
		t.Errorf("resourceTemplates = %v", l)
	}
	for i, want := range map[int]string{3: "provider-upjet-aws", 4: "Microsoft.Storage/storageAccounts/{name}"} {
		c := lines[i]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)
		if !strings.Contains(c["text"].(string), want) {
			t.Errorf("line %d: no %q in:\n%s", i, want, c["text"])
		}
	}
	for _, l := range lines[5:] {
		if e, ok := l["error"].(map[string]any); !ok || e["code"].(float64) != -32002 {
			t.Errorf("want error -32002, got %v", l)
		}
	}
}

func TestPrompts(t *testing.T) {
	get := func(id int, name string, args map[string]any) string {
		return request(id, "prompts/get", map[string]any{"name": name, "arguments": args})
	}
	lines := runSession(t, request(1, "prompts/list", nil)+
		get(2, "import_resource", map[string]any{"id": "arn:aws:s3:::100%s"})+
		get(3, "review_composition", map[string]any{"composition": "kind: Composition"})+
		get(4, "review_composition", nil)+
		get(5, "no_such_prompt", nil))
	if l := lines[0]["result"].(map[string]any)["prompts"].([]any); len(l) != 2 {
		t.Errorf("prompts = %v", l)
	}
	for i, want := range map[int]string{1: "arn:aws:s3:::100%s", 2: "kind: Composition"} {
		m := lines[i]["result"].(map[string]any)["messages"].([]any)[0].(map[string]any)
		if text := m["content"].(map[string]any)["text"].(string); !strings.Contains(text, want) || strings.Contains(text, "%!") {
			t.Errorf("line %d:\n%s", i, text)
		}
	}
	for _, l := range lines[3:] {
		if e, ok := l["error"].(map[string]any); !ok || e["code"].(float64) != -32602 {
			t.Errorf("want error -32602, got %v", l)
		}
	}
	// A prompt must only name tools that exist.
	b, _ := json.Marshal(tools)
	for _, p := range prompts {
		for _, w := range regexp.MustCompile(`[a-z]+(_[a-z]+)+`).FindAllString(p.text, -1) {
			if !strings.Contains(string(b), `"name":"`+w+`"`) {
				t.Errorf("%s names unknown tool %q", p.Name, w)
			}
		}
	}
}
