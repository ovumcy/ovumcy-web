package main

import (
	"bytes"
	"go/ast"
	"go/types"
	"log"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// Tests that build with a policy prove the option, not the production call.
// These two hold the calls themselves: the ones no test can run are read from
// the type-checked source.
func TestASVS_V12_3_1_ServerWiringPassesTheResolvedWebhookPolicy(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}

	want := services.WebhookURLPolicy{AllowHTTP: true, AnyPort: true, Ports: []int{9000}}
	if got := bootstrapOptions(runtimeConfig{WebhookURLPolicy: want}).WebhookURLPolicy; !reflect.DeepEqual(got, want) {
		t.Errorf("bootstrapOptions carries %+v, want config.WebhookURLPolicy %+v", got, want)
	}

	loaded, err := testpackages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
			packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
	}, ".")
	if err != nil {
		t.Fatalf("type-checking cmd/ovumcy: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Errors) > 0 {
		t.Fatalf("cmd/ovumcy must type-check as one package, got %v", loaded)
	}
	pkg := loaded[0]

	// isConfigPolicy reports whether expression reads runtimeConfig.WebhookURLPolicy.
	isConfigPolicy := func(expression ast.Expr) bool {
		selector, ok := expression.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		selection := pkg.TypesInfo.Selections[selector]
		return selection != nil && selection.Kind() == types.FieldVal &&
			selection.Obj().Name() == "WebhookURLPolicy" &&
			types.Identical(selection.Recv(), pkg.Types.Scope().Lookup("runtimeConfig").Type())
	}

	schedulerBuilds, bootCounts := 0, 0
	for _, file := range pkg.Syntax {
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := typeutil.Callee(pkg.TypesInfo, call)
				if callee == nil {
					return true
				}
				switch callee.Name() {
				case "BuildNotifyService":
					if function.Name.Name == "startReminderScheduler" {
						schedulerBuilds++
					}
					if !isConfigPolicy(call.Args[len(call.Args)-1]) {
						t.Errorf("%s builds the notify service without config.WebhookURLPolicy", function.Name.Name)
					}
				case "logPolicyRefusedWebhooks":
					if function.Name.Name == "main" {
						bootCounts++
					}
					settings, ok := call.Args[len(call.Args)-1].(*ast.CallExpr)
					if !ok || len(settings.Args) != 1 || !isConfigPolicy(settings.Args[0]) ||
						typeutil.Callee(pkg.TypesInfo, settings) == nil || typeutil.Callee(pkg.TypesInfo, settings).Name() != "WithURLPolicy" {
						t.Errorf("%s counts refused addresses without WithURLPolicy(config.WebhookURLPolicy)", function.Name.Name)
					}
				}
				return true
			})
		}
	}
	if schedulerBuilds != 1 || bootCounts != 1 {
		t.Fatalf("startReminderScheduler builds %d notify service(s) and main() counts %d time(s), want one of each", schedulerBuilds, bootCounts)
	}
}

func TestASVS_V12_3_1_NotifyAndWebhookCommandsPassTheResolvedPolicy(t *testing.T) {
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("TZ", "UTC")
	t.Setenv("WEBHOOK_ALLOW_HTTP", "true")
	t.Setenv("WEBHOOK_ALLOWED_PORTS", "9000")
	want := services.WebhookURLPolicy{AllowHTTP: true, Ports: []int{9000}}

	var notified, managed services.WebhookURLPolicy
	handlers := cliCommandHandlers{
		runNotify: func(_ db.Config, _ string, _ string, _ *time.Location, _ bool, urlPolicy services.WebhookURLPolicy, _ bool, _ []string) error {
			notified = urlPolicy
			return nil
		},
		runWebhook: func(_ db.Config, _ string, urlPolicy services.WebhookURLPolicy, _ []string) error {
			managed = urlPolicy
			return nil
		},
	}
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	for _, args := range [][]string{{"notify"}, {"webhook", "show", "owner@example.com"}} {
		var logged bytes.Buffer
		log.SetOutput(&logged)
		if handled, err := tryRunCLICommandWithHandlers(args, handlers); !handled || err != nil {
			t.Fatalf("%v: handled=%t err=%v", args, handled, err)
		}
		for _, warning := range webhookURLPolicyWarnings(want) {
			if !strings.Contains(logged.String(), warning) {
				t.Errorf("%v: the log lacks %q", args, warning)
			}
		}
	}
	if !reflect.DeepEqual(notified, want) {
		t.Errorf("notify received %+v, want %+v", notified, want)
	}
	if !reflect.DeepEqual(managed, want) {
		t.Errorf("webhook received %+v, want %+v", managed, want)
	}
}

// A value the server refuses to start on must stop the operator commands too,
// before their handler runs.
func TestASVS_V12_3_1_EveryEntryPointRefusesAMalformedWebhookPolicy(t *testing.T) {
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("TZ", "UTC")
	t.Setenv("WEBHOOK_ALLOWED_PORTS", "443,")

	if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), "WEBHOOK_ALLOWED_PORTS") {
		t.Errorf("server start: got %v, want a refusal naming WEBHOOK_ALLOWED_PORTS", err)
	}

	handlers := cliCommandHandlers{
		runNotify: func(db.Config, string, string, *time.Location, bool, services.WebhookURLPolicy, bool, []string) error {
			t.Error("notify ran under a malformed policy")
			return nil
		},
		runWebhook: func(db.Config, string, services.WebhookURLPolicy, []string) error {
			t.Error("webhook ran under a malformed policy")
			return nil
		},
	}
	for _, args := range [][]string{{"notify"}, {"webhook", "show", "owner@example.com"}} {
		handled, err := tryRunCLICommandWithHandlers(args, handlers)
		if !handled || err == nil || !strings.Contains(err.Error(), "WEBHOOK_ALLOWED_PORTS") {
			t.Errorf("%v: handled=%t err=%v, want a refusal naming WEBHOOK_ALLOWED_PORTS", args, handled, err)
		}
	}
}
