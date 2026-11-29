package main

import (
	"log/slog"
	"os"

	"food-truck-api-go/internal/app"
)

func main() {
	if err := app.Run(os.Args[1:]); err != nil {
		slog.Error("Food Truck", "error", err)
		os.Exit(1)
	}
}
