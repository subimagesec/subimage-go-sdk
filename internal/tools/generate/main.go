// Command generate writes the services and the types of the SDK from the API's
// specification and the names in names.txt. It stops if the specification has something
// that names.txt must decide, so that nothing reaches the public API of the SDK by
// accident.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

func main() {
	log.SetFlags(0)
	specFile := flag.String("spec", "api/openapi.json", "specification to read")
	namesFile := flag.String("names", "api/names.txt", "names to read")
	directory := flag.String("to", ".", "directory to write to")
	flag.Parse()
	if err := run(*specFile, *namesFile, *directory); err != nil {
		log.Fatal(err)
	}
}

func run(specFile, namesFile, directory string) error {
	rawSpec, err := os.ReadFile(specFile)
	if err != nil {
		return err
	}
	rawNames, err := os.ReadFile(namesFile)
	if err != nil {
		return err
	}
	spec, err := parseSpec(rawSpec)
	if err != nil {
		return fmt.Errorf("%s: %w", specFile, err)
	}
	names, err := parseNames(string(rawNames))
	if err != nil {
		return fmt.Errorf("%s: %w", namesFile, err)
	}
	files, err := generate(spec, names)
	if err != nil {
		return err
	}
	for name, content := range files {
		err = errors.Join(err, os.WriteFile(filepath.Join(directory, name), content, 0o644))
	}
	return err
}
