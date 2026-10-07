package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// cnc login links a cloud: iCloud Drive, Google Drive, S3, Dropbox,
// OneDrive, SFTP or any other rclone backend. It walks through rclone's own
// setup questions over cnc's private socket, so passwords and keys never
// appear on a command line, and it always says which service it is
// linking.

type provider struct {
	typ, name, label, note string
}

var providers = []provider{
	{"iclouddrive", "icloud", "iCloud Drive", "Apple ID, password and the 2FA code. Advanced Data Protection must be off and \"Access iCloud Data on the Web\" on. Apple asks again every 30 days."},
	{"drive", "gdrive", "Google Drive", "Leave the questions empty; a browser window opens for you to sign in to Google."},
	{"s3", "s3", "Amazon S3 or compatible (MinIO, Wasabi, Cloudflare R2, …)", "Have the access key, secret key and, for non-AWS services, the endpoint ready."},
	{"dropbox", "dropbox", "Dropbox", "Leave the questions empty; a browser window opens for you to sign in."},
	{"onedrive", "onedrive", "Microsoft OneDrive", "Leave the questions empty; a browser window opens for you to sign in."},
	{"sftp", "sftp", "SFTP server (any SSH machine)", "Host, user, and a password or key file."},
}

type cfgOption struct {
	Name       string `json:"Name"`
	Help       string `json:"Help"`
	DefaultStr string `json:"DefaultStr"`
	Required   bool   `json:"Required"`
	IsPassword bool   `json:"IsPassword"`
	Exclusive  bool   `json:"Exclusive"`
	Examples   []struct {
		Value string `json:"Value"`
		Help  string `json:"Help"`
	} `json:"Examples"`
}

type cfgAnswer struct {
	State  string     `json:"State"`
	Option *cfgOption `json:"Option"`
	Error  string     `json:"Error"`
}

type prompter struct{ in *bufio.Reader }

func (p prompter) line(prompt string) string {
	fmt.Print(prompt)
	s, _ := p.in.ReadString('\n')
	return strings.TrimSpace(s)
}

func (p prompter) secret(prompt string) string {
	fmt.Print(prompt)
	b, _ := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return string(b)
}

// Login links a cloud. arg may name a provider ("icloud", "s3", "gdrive")
// or an rclone backend type; without it, cnc asks.
func Login(arg string) error {
	quietRclone()
	rc, err := StartRC()
	if err != nil {
		return err
	}
	defer rc.Close()
	p := prompter{bufio.NewReader(os.Stdin)}

	prov, ok := findProvider(arg)
	if !ok {
		prov, err = chooseProvider(p, rc)
		if err != nil {
			return err
		}
	}
	fmt.Printf("\nLinking: %s\n%s\n\n", prov.label, prov.note)

	name := p.line(fmt.Sprintf("Name for it in cnc [%s]: ", prov.name))
	if name == "" {
		name = prov.name
	}
	for _, r := range rc.Remotes() {
		if r == name {
			if a := strings.ToLower(p.line(fmt.Sprintf("%q is already linked. Sign in again (renews it)? [Y/n]: ", name))); a == "n" || a == "no" {
				return fmt.Errorf("left %q as it was", name)
			}
		}
	}

	params := map[string]any{}
	if prov.typ == "iclouddrive" {
		// rclone's iCloud setup does not ask for these; it expects them up front.
		params["apple_id"] = p.line("Apple ID (email): ")
		params["password"] = p.secret("Apple ID password: ")
	}
	existed := false
	for _, r := range rc.Remotes() {
		existed = existed || r == name
	}
	var ans cfgAnswer
	err = rc.Call("config/create", map[string]any{
		"name": name, "type": prov.typ, "parameters": params,
		"opt": map[string]any{"obscure": true, "nonInteractive": true, "all": prov.typ != "iclouddrive"},
	}, &ans)
	delete(params, "password")
	retries := 0
	for err == nil && ans.State != "" && ans.Option != nil {
		if ans.Error != "" {
			fmt.Println("  " + friendlyFor(prov.typ, ans.Error))
		}
		reply := ask(p, ans.Option)
		if ans.Option.IsPassword && reply != "" {
			// rclone stores passwords obscured and does not do it for
			// answers given step by step, so obscure it here.
			var ob struct {
				Obscured string `json:"obscured"`
			}
			if err := rc.Call("core/obscure", map[string]any{"clear": reply}, &ob); err == nil {
				reply = ob.Obscured
			}
		}
		var next cfgAnswer
		err = rc.Call("config/update", map[string]any{
			"name": name, "parameters": map[string]any{},
			"opt": map[string]any{"continue": true, "state": ans.State, "result": reply, "nonInteractive": true, "obscure": true, "all": prov.typ != "iclouddrive"},
		}, &next)
		// A wrong or expired code: say so plainly and ask again.
		if err != nil && is2FA(ans.Option) && retries < 3 {
			fmt.Println("  " + friendlyFor(prov.typ, err.Error()))
			retries++
			err = nil
			continue
		}
		ans = next
	}
	if err == nil && ans.Error != "" {
		err = fmt.Errorf("%s", ans.Error)
	}
	if err != nil {
		if !existed {
			// Do not leave a half-made remote (with the password) behind.
			rc.Call("config/delete", map[string]any{"name": name}, nil)
		}
		return fmt.Errorf("%s", friendlyFor(prov.typ, err.Error()))
	}
	saveLoginTime(name)
	fmt.Printf("\nLinked %s as %q.\n", prov.label, name)
	fmt.Printf("  %-22s mounts it at %s (files download when opened)\n", "cnc setup "+name, mountDir(name))
	fmt.Printf("  %-22s then press F10 to open it in a pane\n", "cnc")
	return nil
}

func findProvider(arg string) (provider, bool) {
	for _, p := range providers {
		if arg != "" && (arg == p.name || arg == p.typ) {
			return p, true
		}
	}
	if arg != "" {
		return provider{arg, arg, arg, "Answer rclone's questions; Enter keeps the suggested value."}, true
	}
	return provider{}, false
}

func chooseProvider(p prompter, rc *RC) (provider, error) {
	fmt.Println("Which cloud do you want to link?")
	for i, pr := range providers {
		fmt.Printf("  %d) %s\n", i+1, pr.label)
	}
	fmt.Printf("  %d) another service rclone supports\n", len(providers)+1)
	for {
		a := p.line("Number: ")
		n, err := strconv.Atoi(a)
		switch {
		case err == nil && n >= 1 && n <= len(providers):
			return providers[n-1], nil
		case err == nil && n == len(providers)+1:
			return otherProvider(p, rc)
		}
		fmt.Println("  pick one of the numbers above")
	}
}

func otherProvider(p prompter, rc *RC) (provider, error) {
	var out struct {
		Providers []struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		} `json:"providers"`
	}
	if err := rc.Call("config/providers", nil, &out); err != nil {
		return provider{}, err
	}
	sort.Slice(out.Providers, func(i, j int) bool { return out.Providers[i].Name < out.Providers[j].Name })
	for _, pr := range out.Providers {
		fmt.Printf("  %-16s %s\n", pr.Name, pr.Description)
	}
	for {
		t := p.line("Type (first column): ")
		for _, pr := range out.Providers {
			if pr.Name == t {
				return provider{pr.Name, pr.Name, pr.Description, "Answer rclone's questions; Enter keeps the suggested value."}, nil
			}
		}
		fmt.Println("  not in the list")
	}
}

// ask shows one of rclone's setup questions and returns the answer.
func ask(p prompter, o *cfgOption) string {
	help := strings.TrimSpace(o.Help)
	first, rest, _ := strings.Cut(help, "\n")
	fmt.Println()
	fmt.Println(first)
	if rest = strings.TrimSpace(rest); rest != "" && len(rest) < 400 {
		for _, l := range strings.Split(rest, "\n") {
			fmt.Println("  " + l)
		}
	}
	for i, e := range o.Examples {
		h := strings.SplitN(e.Help, "\n", 2)[0]
		if e.Value == "" {
			fmt.Printf("  %d) (empty)  %s\n", i+1, h)
		} else {
			fmt.Printf("  %d) %s  %s\n", i+1, e.Value, h)
		}
	}
	prompt := o.Name
	if o.DefaultStr != "" {
		prompt += " [" + o.DefaultStr + "]"
	}
	prompt += ": "
	for {
		var a string
		if o.IsPassword {
			a = p.secret(prompt)
		} else {
			a = p.line(prompt)
		}
		if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= len(o.Examples) && !o.IsPassword {
			return o.Examples[n-1].Value
		}
		if a == "" {
			a = o.DefaultStr
		}
		if a == "" && o.Required {
			fmt.Println("  this one is needed")
			continue
		}
		return a
	}
}

func is2FA(o *cfgOption) bool {
	return o != nil && (strings.Contains(strings.ToLower(o.Help), "2fa") || strings.Contains(strings.ToLower(o.Name), "2fa"))
}

// friendlyFor is friendly, but only blames Apple when it is iCloud.
func friendlyFor(typ, msg string) string {
	f := friendly(msg)
	if typ != "iclouddrive" && f == appleRejected {
		return msg
	}
	return f
}

const appleRejected = "Apple did not accept the Apple ID or password."

// friendly turns Apple's and rclone's raw errors into one readable line.
func friendly(msg string) string {
	if i := strings.Index(msg, "{"); i >= 0 {
		var body struct {
			Errors []struct {
				Message string `json:"message"`
			} `json:"service_errors"`
		}
		if json.Unmarshal([]byte(strings.Trim(msg[i:], `"`)), &body) == nil && len(body.Errors) > 0 {
			msg = body.Errors[0].Message
		} else if unq, err := strconv.Unquote(`"` + strings.Trim(msg[i:], `"`) + `"`); err == nil {
			if json.Unmarshal([]byte(unq), &body) == nil && len(body.Errors) > 0 {
				msg = body.Errors[0].Message
			}
		}
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "incorrect verification code"):
		return "That code was wrong or has expired. Use the newest code from your phone."
	case strings.Contains(low, "invalid") && strings.Contains(low, "password"),
		strings.Contains(low, "401") && strings.Contains(low, "auth"):
		return appleRejected
	}
	return msg
}

// loginCommand runs `cnc login` from inside the commander (F10, then "link a cloud").
func loginCommand() *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = "cnc"
	}
	return exec.Command("sh", "-c", `"$0" login; printf '\nPress Enter to go back to cnc '; read _`, self)
}
