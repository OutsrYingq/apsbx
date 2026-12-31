package cli

import (
	"context"
	"strings"
)

func (a *App) cmdDoctor(ctx context.Context, cf CommonFlags, args []string) int {
	fs := a.newSubFlagSet("doctor", &cf)
	if ok, code := a.parseSubFlags("doctor", fs, args, false); !ok {
		return code
	}
	client, store, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("doctor", err.Error())
	}

	caps, err := client.Capabilities(ctx)
	if err != nil {
		return a.emitError("doctor", err, errorHint{})
	}
	return a.emitSuccess(map[string]any{
		"ok":               true,
		"op":               "doctor",
		"baseUrl":          client.BaseURL(),
		"journalDir":       store.RootDir(),
		"contractBaseline": ContractBaseline,
		"capabilities":     caps,
	})
}

func (a *App) cmdTemplates(ctx context.Context, cf CommonFlags, args []string) int {
	var name string
	fs := a.newSubFlagSet("templates", &cf)
	fs.StringVar(&name, "name", "", "Optional template name to inspect")
	if ok, code := a.parseSubFlags("templates", fs, args, false); !ok {
		return code
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("templates", err.Error())
	}

	name = strings.TrimSpace(name)
	if name != "" {
		tpl, err := client.GetTemplate(ctx, name)
		if err != nil {
			return a.emitError("templates", err, errorHint{})
		}
		return a.emitSuccess(map[string]any{
			"ok":       true,
			"op":       "templates",
			"template": tpl,
		})
	}

	list, err := client.ListTemplates(ctx)
	if err != nil {
		return a.emitError("templates", err, errorHint{})
	}
	return a.emitSuccess(map[string]any{
		"ok":    true,
		"op":    "templates",
		"items": list.Items,
		"count": len(list.Items),
	})
}
