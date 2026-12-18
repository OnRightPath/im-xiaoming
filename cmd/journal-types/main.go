package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"im-xiaoming/internal/kernel/agenda"
	"im-xiaoming/internal/kernel/journal"
	"im-xiaoming/internal/kernel/projection"
)

const target = "web/src/kernel/journal.generated.ts"

func fieldType(field reflect.Type) string {
	switch field {
	case reflect.TypeFor[time.Time]():
		return "string"
	case reflect.TypeFor[journal.EventKind]():
		return "JournalKind"
	case reflect.TypeFor[json.RawMessage]():
		return "unknown"
	}
	switch field.Kind() {
	case reflect.Pointer:
		return fieldType(field.Elem())
	case reflect.Struct:
		if field.PkgPath() == reflect.TypeFor[agenda.Item]().PkgPath() {
			return "Agenda" + field.Name()
		}
		panic("unsupported field type: " + field.String())
	case reflect.Map:
		return "Record<string, " + fieldType(field.Elem()) + ">"
	case reflect.Slice:
		return fieldType(field.Elem()) + "[]"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int64, reflect.Uint64:
		return "number"
	case reflect.String:
		return "string"
	default:
		panic("unsupported field type: " + field.String())
	}
}

func generate(root string) ([]byte, error) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, "internal/kernel/journal/event.go"), nil, 0)
	if err != nil {
		return nil, err
	}
	var output strings.Builder
	output.WriteString("export type JournalKind =\n")
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.CONST {
			continue
		}
		for _, spec := range group.Specs {
			value := spec.(*ast.ValueSpec)
			if name, ok := value.Type.(*ast.Ident); !ok || name.Name != "EventKind" {
				continue
			}
			for index, expr := range value.Values {
				literal, ok := expr.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return nil, fmt.Errorf("expected a string literal for journal.%s", value.Names[index].Name)
				}
				kind, err := strconv.Unquote(literal.Value)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&output, "  | %q\n", kind)
			}
		}
	}
	for _, model := range []any{journal.Event{}, journal.FileMutation{}, journal.TextDelta{}, projection.QueueItem{}, projection.UserMessage{}, projection.SnapshotView{}, agenda.Slot{}, agenda.Schedule{}, agenda.Exception{}, agenda.Source{}, agenda.Item{}, agenda.Action{}, agenda.Approval{}, agenda.Run{}, agenda.Receipt{}, agenda.Fact{}, agenda.State{}, agenda.Entry{}} {
		typ := reflect.TypeOf(model)
		typeName := typ.Name()
		if typ.PkgPath() == reflect.TypeFor[agenda.Item]().PkgPath() {
			typeName = "Agenda" + typeName
		}
		fmt.Fprintf(&output, "\nexport interface %s {\n", typeName)
		for index := 0; index < typ.NumField(); index++ {
			field := typ.Field(index)
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || name == "-" {
				continue
			}
			if name == "" {
				return nil, fmt.Errorf("missing JSON tag on %s.%s", typ.Name(), field.Name)
			}
			if strings.Contains(options, "omit") {
				name += "?"
			}
			fmt.Fprintf(&output, "  %s: %s\n", name, fieldType(field.Type))
		}
		output.WriteString("}\n")
	}
	return []byte(output.String()), nil
}

func main() {
	data, err := generate(".")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		panic(err)
	}
}
