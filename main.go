package main

import (
	"fmt"

	"github.com/majikmate/gh-mmc/cmd/root"
)

func main() {
	cmd := root.NewRootCmd()
	err := cmd.Execute()

	if err != nil {
		fmt.Println(err)
	}
}
