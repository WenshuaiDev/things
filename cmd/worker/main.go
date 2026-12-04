package main

import (
	"flag"
	"fmt"
	"os"

	"things/internal/services/worker"
)

func main() {
	confPath := flag.String("conf", "", "config file path")
	flag.Parse()
	if err := worker.Run(*confPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
