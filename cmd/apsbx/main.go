package main

import (
	"context"
	"os"

	"github.com/OutsrYingq/apsbx/internal/cli"
)

func main() {
	app := cli.NewApp()
	code := app.Run(context.Background(), os.Args[1:])
	os.Exit(code)
}
