package main

import (
	"fmt"
	"regexp"
	"strings"
)

// The tool is an allow-list: a verb, a flag or an output format that is not
// named here is refused. Nothing an agent sends can choose the cluster, the
// identity or a file on this machine, and nothing can change the cluster.

// maxArgs and maxArgBytes bound one call.
const (
	maxArgs     = 32
	maxArgBytes = 512
)

// verbs are the kubectl commands that only read.
var verbs = map[string]bool{
	"get": true, "describe": true, "top": true, "logs": true, "events": true, "api-resources": true, "explain": true,
}

// flags maps each accepted flag to whether it takes a value. Flags that pick
// a kubeconfig, context, server or identity, read or write a local file,
// send a raw request or keep the command running are absent on purpose.
var flags = map[string]bool{
	"--namespace": true, "-n": true, "--all-namespaces": false, "-A": false,
	"--output": true, "-o": true, "--selector": true, "-l": true, "--field-selector": true,
	"--label-columns": true, "-L": true, "--show-labels": false, "--show-kind": false, "--no-headers": false,
	"--sort-by": true, "--ignore-not-found": false, "--chunk-size": true,
	"--container": true, "-c": true, "--all-containers": false, "--previous": false, "-p": false,
	"--tail": true, "--since": true, "--since-time": true, "--timestamps": false, "--limit-bytes": true, "--prefix": false,
	"--containers": false, "--sum": false,
	"--for": true, "--types": true,
	"--api-group": true, "--namespaced": true, "--verbs": true,
	"--recursive": false, "--api-version": true,
}

// output accepts the formats that print to standard output from the object
// alone. Templates and columns read from a file are refused.
var output = regexp.MustCompile(`^(json|yaml|wide|name|jsonpath=.+|jsonpath-as-json=.+|custom-columns=.+)$`)

// positional accepts resource types and names: type, type/name, type.group,
// comma lists and plain names.
var positional = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._,/:-]*$`)

// validate returns the reason one kubectl call is refused, or nil.
func validate(args []string) error {
	if len(args) == 0 || len(args) > maxArgs {
		return fmt.Errorf("give between 1 and %d arguments, starting with one of: get, describe, top, logs, events, api-resources, explain", maxArgs)
	}
	if !verbs[args[0]] {
		return fmt.Errorf("%q is not allowed; this tool only reads, with: get, describe, top, logs, events, api-resources, explain", args[0])
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "" || len(arg) > maxArgBytes || strings.ContainsAny(arg, "\x00\n\r") {
			return fmt.Errorf("argument %d is empty, too long or holds a control character", i+1)
		}
		if !strings.HasPrefix(arg, "-") {
			if !positional.MatchString(arg) {
				return fmt.Errorf("%q is not a resource type or name", arg)
			}
			continue
		}
		name, value, joined := splitFlag(arg)
		takesValue, known := flags[name]
		switch {
		case !known:
			return fmt.Errorf("the flag %q is not allowed", name)
		case !takesValue && joined:
			return fmt.Errorf("the flag %q takes no value", name)
		case takesValue && !joined:
			i++
			if i >= len(args) {
				return fmt.Errorf("the flag %q needs a value", name)
			}
			// A value that looks like a flag is refused: write --flag=value
			// for one that starts with a dash, so no flag hides as a value.
			if value = args[i]; strings.HasPrefix(value, "-") {
				return fmt.Errorf("the value of %q starts with a dash; write %s=VALUE", name, name)
			}
		}
		if takesValue {
			if value == "" || len(value) > maxArgBytes || strings.ContainsAny(value, "\x00\n\r") {
				return fmt.Errorf("the value of %q is empty, too long or holds a control character", name)
			}
			if (name == "-o" || name == "--output") && !output.MatchString(value) {
				return fmt.Errorf("the output format %q is not allowed; use json, yaml, wide, name, jsonpath=... or custom-columns=...", value)
			}
		}
	}
	return nil
}

// splitFlag separates "--flag=value" and "-nvalue" into name and value.
func splitFlag(arg string) (name, value string, joined bool) {
	if strings.HasPrefix(arg, "--") {
		if name, value, joined = strings.Cut(arg, "="); joined {
			return name, value, true
		}
		return arg, "", false
	}
	if len(arg) > 2 {
		return arg[:2], strings.TrimPrefix(arg[2:], "="), true
	}
	return arg, "", false
}
