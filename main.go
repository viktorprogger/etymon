package main

import (
	"log"

	"github.com/viktorprogger/php-etymon/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
