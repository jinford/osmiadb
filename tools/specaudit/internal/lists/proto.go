package lists

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

var (
	protoService = regexp.MustCompile(`^service\s+(\w+)\s*\{$`)
	protoRPC     = regexp.MustCompile(`^rpc\s+(\w+)\s*\(\s*(stream\s+)?([\w.]+)\s*\)\s*returns\s*\(\s*(stream\s+)?([\w.]+)\s*\)\s*;$`)
	protoMessage = regexp.MustCompile(`^message\s+(\w+)\s*\{(\s*\})?$`)
	protoEnum    = regexp.MustCompile(`^enum\s+(\w+)\s*\{$`)
	protoOneof   = regexp.MustCompile(`^oneof\s+(\w+)\s*\{$`)
	protoField   = regexp.MustCompile(`^(repeated\s+|optional\s+)?(map\s*<\s*[\w.]+\s*,\s*[\w.]+\s*>|[\w.]+)\s+(\w+)\s*=\s*(\d+)\s*;$`)
	protoValue   = regexp.MustCompile(`^(\w+)\s*=\s*(-?\d+)\s*;$`)
	protoIgnored = regexp.MustCompile(`^(syntax|package|import|option|reserved)\b`)
)

// protoList adds the services, the RPCs, the messages, the fields, the enums,
// and the enum values of the Protobuf code blocks of the place.
func protoList(x *extraction) {
	for _, b := range x.blocks {
		if b.Kind == mdoc.Code && b.Info == "protobuf" {
			x.proto(b)
		}
	}
}

type protoScope struct {
	kind string // "service", "message", "enum", or "oneof"
	name string // the full name, such as "EmitMutation.OnConflict"
}

// proto reads one code block. Each declaration must be on its own line, and
// a comment runs from "//" to the end of the line.
func (x *extraction) proto(b mdoc.Block) {
	var stack []protoScope
	top := func() protoScope {
		if len(stack) == 0 {
			return protoScope{}
		}
		return stack[len(stack)-1]
	}
	// owner is the message that holds a field, skipping a oneof.
	owner := func() protoScope {
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].kind != "oneof" {
				return stack[i]
			}
		}
		return protoScope{}
	}
	qualify := func(name string) string {
		if s := owner(); s.kind == "message" {
			return s.name + "." + name
		}
		return name
	}
	for i, raw := range strings.Split(b.Code, "\n") {
		line := b.Line + 1 + i
		s, _, _ := strings.Cut(raw, "//")
		s = strings.TrimSpace(s)
		if s == "" || protoIgnored.MatchString(s) {
			continue
		}
		if s == "}" {
			if len(stack) == 0 {
				x.fail(fmt.Errorf("%s:%d: a closing brace has no opening brace", x.doc.Path, line))
				return
			}
			stack = stack[:len(stack)-1]
			continue
		}
		switch t := top(); {
		case protoService.MatchString(s) && t.kind == "":
			name := protoService.FindStringSubmatch(s)[1]
			x.add(line, "service", name)
			stack = append(stack, protoScope{"service", name})
		case t.kind == "service" && protoRPC.MatchString(s):
			m := protoRPC.FindStringSubmatch(s)
			x.add(line, "rpc", t.name+"."+m[1],
				Attr{"request", strings.TrimSpace(m[2] + m[3])},
				Attr{"response", strings.TrimSpace(m[4] + m[5])})
		case protoMessage.MatchString(s) && (t.kind == "" || t.kind == "message"):
			m := protoMessage.FindStringSubmatch(s)
			name := qualify(m[1])
			x.add(line, "message", name)
			if m[2] == "" {
				stack = append(stack, protoScope{"message", name})
			}
		case protoEnum.MatchString(s) && (t.kind == "" || t.kind == "message"):
			name := qualify(protoEnum.FindStringSubmatch(s)[1])
			x.add(line, "enum", name)
			stack = append(stack, protoScope{"enum", name})
		case protoOneof.MatchString(s) && t.kind == "message":
			stack = append(stack, protoScope{"oneof", protoOneof.FindStringSubmatch(s)[1]})
		case (t.kind == "message" || t.kind == "oneof") && protoField.MatchString(s):
			m := protoField.FindStringSubmatch(s)
			typ := strings.Join(strings.Fields(strings.TrimSpace(m[1])+" "+m[2]), " ")
			oneof := ""
			if t.kind == "oneof" {
				oneof = t.name
			}
			x.add(line, "field", owner().name+"."+m[3], Attr{"type", typ}, Attr{"number", m[4]}, Attr{"oneof", oneof})
		case t.kind == "enum" && protoValue.MatchString(s):
			m := protoValue.FindStringSubmatch(s)
			x.add(line, "enum_value", t.name+"."+m[1], Attr{"number", m[2]})
		default:
			x.fail(fmt.Errorf("%s:%d: cannot read the Protobuf line %q", x.doc.Path, line, s))
			return
		}
	}
	if len(stack) > 0 {
		x.fail(fmt.Errorf("%s:%d: %s %s has no closing brace", x.doc.Path, b.Line, top().kind, top().name))
	}
}
