package apperror

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// declaredCodes reads the constants from the source, so that a new code
// without a definition fails the test.
func declaredCodes(t *testing.T) []Code {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "apperror.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []Code
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if typ, ok := spec.Type.(*ast.Ident); ok && typ.Name == "Code" {
			value, err := strconv.Unquote(spec.Values[0].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			found = append(found, Code(value))
		}
		return true
	})
	return found
}

func TestEveryCodeSurvivesTheWire(t *testing.T) {
	t.Parallel()
	declared := declaredCodes(t)
	if len(declared) < 20 || len(declared) != len(definitions) {
		t.Fatalf("%d codes declared, %d defined", len(declared), len(definitions))
	}
	for _, code := range declared {
		d, ok := definitions[code]
		if !ok {
			t.Errorf("%s has no definition", code)
			continue
		}
		if d.http < 400 || d.grpc == codes.OK || d.message == "" {
			t.Errorf("%s has an incomplete definition: %+v", code, d)
		}
		if got := FromStatus(ToStatus(New(code)).Err()); got.Code != code {
			t.Errorf("%s arrived as %s", code, got.Code)
		}
	}
}

func TestFieldsSurviveTheWire(t *testing.T) {
	t.Parallel()
	want := []Field{{"email", "email"}, {"password", "min"}}
	got := FromStatus(ToStatus(Invalid(want...)).Err())
	if got.Code != ValidationFailed || !reflect.DeepEqual(got.Fields, want) {
		t.Errorf("got %s %v", got.Code, got.Fields)
	}
}

func TestInternalDetailsStayInside(t *testing.T) {
	t.Parallel()
	const secret = `duplicate key value violates unique constraint "users_email_key"`
	for name, err := range map[string]error{
		"plain":        errors.New(secret),
		"wrapped":      fmt.Errorf("insert user: %w", errors.New(secret)),
		"with a cause": Wrap(NotFound, errors.New(secret)),
		"unknown code": Wrap("MADE_UP", errors.New(secret)),
		"raw status":   status.Error(codes.NotFound, secret),
	} {
		st := ToStatus(err)
		if strings.Contains(fmt.Sprint(st.Proto()), "users_email_key") {
			t.Errorf("%s: cause leaked: %v", name, st.Proto())
		}
		if !strings.Contains(From(err).Error(), secret) {
			t.Errorf("%s: cause is missing for the logs", name)
		}
	}
}

func TestClassification(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		got  Code
		want Code
	}{
		{"plain error", From(errors.New("x")).Code, Internal},
		{"deadline", From(fmt.Errorf("query: %w", context.DeadlineExceeded)).Code, UpstreamTimeout},
		{"service down", FromStatus(status.Error(codes.Unavailable, "x")).Code, ServiceUnavailable},
		{"slow service", FromStatus(status.Error(codes.DeadlineExceeded, "x")).Code, UpstreamTimeout},
		{"unimplemented", FromStatus(status.Error(codes.Unimplemented, "x")).Code, Internal},
		{"rejected caller", FromStatus(status.Error(codes.PermissionDenied, "x")).Code, Internal},
		{"not a status", FromStatus(errors.New("x")).Code, Internal},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %s, want %s", tt.name, tt.got, tt.want)
		}
	}
	if FromStatus(nil) != nil {
		t.Error("FromStatus(nil) is not nil")
	}
	if got := ToStatus(context.Canceled).Code(); got != codes.Canceled {
		t.Errorf("canceled = %s", got)
	}
}
