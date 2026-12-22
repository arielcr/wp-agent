package anthropic

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
)

// Strict tool use compiles every tool schema into a grammar and accepts only
// part of JSON Schema. The rules here follow
// https://platform.claude.com/docs/en/build-with-claude/structured-outputs/schema-rules.
// Breaking most of them is a 400. A few are worse: the API accepts minLength,
// maxLength and a reference to the root schema, then doesn't hold the model to
// them. The adapter refuses all of them before anything is sent.

// The limits across the strict schemas of one request, for Claude 5.5 and
// earlier. Later models allow 256 strict tools, but the adapter keeps these
// whatever the model: a fallback can run on an earlier model, which then can't
// enforce a schema over its limits, and the API doesn't reject that up front.
const (
	maxStrictTools    = 20
	maxOptionalParams = 24
	maxUnionParams    = 16
)

// schemaCounts adds up, across the tools of a request, what the limits count.
type schemaCounts struct {
	// optional counts the parameters that their object doesn't require, at
	// any depth.
	optional int
	// unions counts the parameters that use anyOf or a list of types.
	unions int
}

func (c schemaCounts) check() error {
	if c.optional > maxOptionalParams {
		return fmt.Errorf("anthropic: the tools have %d optional parameters: strict tool use allows at most %d in a request, "+
			"counting every parameter that isn't required", c.optional, maxOptionalParams)
	}
	if c.unions > maxUnionParams {
		return fmt.Errorf("anthropic: the tools have %d parameters with union types (anyOf or a list of types): "+
			"strict tool use allows at most %d in a request", c.unions, maxUnionParams)
	}
	return nil
}

// inputSchema converts a tool's JSON Schema for strict tool use and adds its
// parameters to counts. It adds "additionalProperties": false at the top when
// the schema leaves it out, and refuses what strict tool use doesn't accept.
// The properties go out as written, key order included, so the tools are the
// same bytes on every request and the cached prefix holds.
func inputSchema(raw json.RawMessage, counts *schemaCounts) (sdk.BetaToolInputSchemaParam, error) {
	var tree map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&tree); err != nil {
		return sdk.BetaToolInputSchemaParam{}, fmt.Errorf("the schema is not a JSON object: %w", err)
	}
	if tree == nil {
		return sdk.BetaToolInputSchemaParam{}, errors.New("the schema is not a JSON object")
	}
	if tree["type"] != "object" {
		return sdk.BetaToolInputSchemaParam{}, errors.New(`the schema's "type" must be "object"`)
	}
	if _, ok := tree["additionalProperties"]; !ok {
		tree["additionalProperties"] = false
	}
	c := checker{counts: counts, refs: map[string][]string{}}
	if err := c.walk(tree, "", "#", "#"); err != nil {
		return sdk.BetaToolInputSchemaParam{}, err
	}
	if err := c.recursion(); err != nil {
		return sdk.BetaToolInputSchemaParam{}, err
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return sdk.BetaToolInputSchemaParam{}, fmt.Errorf("the schema is not a JSON object: %w", err)
	}
	schema := sdk.BetaToolInputSchemaParam{ExtraFields: map[string]any{"additionalProperties": false}}
	for key, value := range top {
		switch key {
		case "type", "additionalProperties":
		case "properties":
			schema.Properties = value
		case "required":
			if err := json.Unmarshal(value, &schema.Required); err != nil {
				return sdk.BetaToolInputSchemaParam{}, fmt.Errorf(`the schema's "required" must be a list of names: %w`, err)
			}
		default:
			schema.ExtraFields[key] = value
		}
	}
	return schema, nil
}

// unsupportedKeywords return a 400: numerical constraints, the array keywords
// other than items and a minItems of 0 or 1, oneOf and not.
var unsupportedKeywords = []string{
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"maxItems", "uniqueItems", "prefixItems", "additionalItems", "unevaluatedItems",
	"contains", "minContains", "maxContains",
	"oneOf", "not",
}

// unenforcedKeywords are accepted but not enforced. Tools check such limits
// themselves, and a schema shouldn't promise what the API doesn't hold the
// model to.
var unenforcedKeywords = []string{"minLength", "maxLength"}

// annotations may stand next to anyOf. Any other keyword there is a 400.
var annotations = []string{"title", "description", "default", "examples", "$comment", "deprecated", "readOnly", "writeOnly"}

// checker walks one tool schema.
type checker struct {
	counts *schemaCounts
	// refs maps each definition, by its JSON pointer, to the targets of the
	// references inside it. The root is "#".
	refs map[string][]string
	// defs lists the definitions in the order found, for stable errors.
	defs []string
}

// walk checks node and its subschemas. path names node in errors, ptr is its
// JSON pointer and def is the pointer of the definition it belongs to.
func (c *checker) walk(node map[string]any, path, ptr, def string) error {
	where := cmp.Or(path, "the schema")
	for _, key := range unsupportedKeywords {
		if _, ok := node[key]; ok {
			return fmt.Errorf("%s: strict tool use doesn't support %q", where, key)
		}
	}
	for _, key := range unenforcedKeywords {
		if _, ok := node[key]; ok {
			return fmt.Errorf("%s: strict tool use accepts %q but doesn't enforce it: "+
				"check it in the tool and state the limit in the description", where, key)
		}
	}
	if n, ok := node["minItems"]; ok && n != json.Number("0") && n != json.Number("1") {
		return fmt.Errorf(`%s: strict tool use supports "minItems" of 0 or 1 only`, where)
	}
	extra, ok := node["additionalProperties"]
	if (ok && extra != false) || (!ok && isObject(node)) {
		return fmt.Errorf(`%s: strict tool use needs "additionalProperties": false on every object`, where)
	}
	for _, key := range []string{"enum", "const"} {
		if err := checkValues(node, key, where); err != nil {
			return err
		}
	}
	if err := c.ref(node, where, def); err != nil {
		return err
	}
	if _, ok := node["anyOf"]; ok {
		for _, key := range slices.Sorted(maps.Keys(node)) {
			if key != "anyOf" && !slices.Contains(annotations, key) {
				return fmt.Errorf(`%s: strict tool use doesn't support "anyOf" next to %q`, where, key)
			}
		}
	}
	if err := checkAllOf(node, where); err != nil {
		return err
	}
	return c.children(node, path, ptr, def)
}

// ref records a reference inside def. A reference outside the schema, or to
// the root, is refused.
func (c *checker) ref(node map[string]any, where, def string) error {
	value, ok := node["$ref"]
	if !ok {
		return nil
	}
	ref, ok := value.(string)
	switch {
	case !ok:
		return fmt.Errorf(`%s: "$ref" must be a string`, where)
	case ref == "#":
		return fmt.Errorf(`%s: strict tool use doesn't support recursive schemas, and "$ref": "#" refers to the root`, where)
	case !strings.HasPrefix(ref, "#/"):
		return fmt.Errorf("%s: strict tool use doesn't support an external \"$ref\" (%s)", where, ref)
	}
	c.refs[def] = append(c.refs[def], ref)
	return nil
}

// children walks the subschemas of node and counts its parameters.
func (c *checker) children(node map[string]any, path, ptr, def string) error {
	if props, ok := node["properties"]; ok {
		named, ok := props.(map[string]any)
		if !ok {
			return fmt.Errorf(`%s: "properties" must be an object`, cmp.Or(path, "the schema"))
		}
		required, _ := node["required"].([]any)
		for _, name := range slices.Sorted(maps.Keys(named)) {
			child, ok := named[name].(map[string]any)
			childPath := join(path, "properties", name)
			if !ok {
				return fmt.Errorf("%s: must be a schema object", childPath)
			}
			if !slices.Contains(required, any(name)) {
				c.counts.optional++
			}
			if isUnion(child) {
				c.counts.unions++
			}
			if err := c.walk(child, childPath, ptr+"/properties/"+escapePointer(name), def); err != nil {
				return err
			}
		}
	}
	for _, key := range []string{"$defs", "definitions"} {
		defs, ok := node[key]
		if !ok {
			continue
		}
		named, ok := defs.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %q must be an object", cmp.Or(path, "the schema"), key)
		}
		for _, name := range slices.Sorted(maps.Keys(named)) {
			childPtr := ptr + "/" + key + "/" + escapePointer(name)
			c.defs = append(c.defs, childPtr)
			if err := c.child(named[name], join(path, key, name), childPtr, childPtr); err != nil {
				return err
			}
		}
	}
	if items, ok := node["items"]; ok {
		if err := c.child(items, join(path, "items"), ptr+"/items", def); err != nil {
			return err
		}
	}
	for _, key := range []string{"anyOf", "allOf"} {
		value, ok := node[key]
		if !ok {
			continue
		}
		list, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s: %q must be a list", cmp.Or(path, "the schema"), key)
		}
		for i, child := range list {
			n := strconv.Itoa(i)
			if err := c.child(child, join(path, key, n), ptr+"/"+key+"/"+n, def); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *checker) child(child any, path, ptr, def string) error {
	schema, ok := child.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: must be a schema object", path)
	}
	return c.walk(schema, path, ptr, def)
}

// recursion refuses a definition that refers back to itself, directly or
// through others.
func (c *checker) recursion() error {
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(def string) error
	visit = func(def string) error {
		switch state[def] {
		case visiting:
			return fmt.Errorf("%s: strict tool use doesn't support recursive schemas, and this definition refers back to itself", def)
		case done:
			return nil
		}
		state[def] = visiting
		for _, ref := range c.refs[def] {
			if err := visit(ref); err != nil {
				return err
			}
		}
		state[def] = done
		return nil
	}
	for _, def := range c.defs {
		if err := visit(def); err != nil {
			return err
		}
	}
	return nil
}

// checkValues refuses an enum or const that holds an array or an object.
func checkValues(node map[string]any, key, where string) error {
	value, ok := node[key]
	if !ok {
		return nil
	}
	values := []any{value}
	if key == "enum" {
		list, ok := value.([]any)
		if !ok {
			return fmt.Errorf(`%s: "enum" must be a list`, where)
		}
		values = list
	}
	for _, v := range values {
		switch v.(type) {
		case string, json.Number, bool, nil:
		default:
			return fmt.Errorf("%s: strict tool use supports only strings, numbers, booleans and null in %q", where, key)
		}
	}
	return nil
}

// checkAllOf refuses an allOf whose schemas have different types, or that
// combines two or more schemas when one holds $ref, anyOf or allOf.
func checkAllOf(node map[string]any, where string) error {
	list, ok := node["allOf"].([]any)
	if !ok {
		return nil
	}
	var types []string
	for _, child := range list {
		schema, ok := child.(map[string]any)
		if !ok {
			continue // children reports it
		}
		if len(list) > 1 {
			for _, key := range []string{"$ref", "anyOf", "allOf"} {
				if _, ok := schema[key]; ok {
					return fmt.Errorf(`%s: strict tool use doesn't support "allOf" of two or more schemas when one holds %q`, where, key)
				}
			}
		}
		if t, ok := schema["type"]; ok {
			b, err := json.Marshal(t)
			if err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			if !slices.Contains(types, string(b)) {
				types = append(types, string(b))
			}
		}
	}
	if len(types) > 1 {
		return fmt.Errorf(`%s: strict tool use doesn't support "allOf" with conflicting types (%s)`, where, strings.Join(types, ", "))
	}
	return nil
}

// isObject reports whether a schema's type is, or includes, "object".
func isObject(node map[string]any) bool {
	switch t := node["type"].(type) {
	case string:
		return t == "object"
	case []any:
		return slices.Contains(t, any("object"))
	}
	return false
}

// isUnion reports whether a parameter uses anyOf or a list of types.
func isUnion(node map[string]any) bool {
	_, anyOf := node["anyOf"]
	_, list := node["type"].([]any)
	return anyOf || list
}

// escapePointer escapes a name for a JSON pointer.
func escapePointer(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
}

func join(path string, parts ...string) string {
	if path == "" {
		return strings.Join(parts, ".")
	}
	return path + "." + strings.Join(parts, ".")
}
