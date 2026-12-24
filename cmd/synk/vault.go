package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/api"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// cmdVault shows and sets how much history the vault keeps, and releases
// and clears its copies (decision 0021).
func cmdVault(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "":
		if len(args) > 0 {
			return fmt.Errorf("vault: unexpected argument %q", args[0])
		}
		t, err := connect("")
		if err != nil {
			return err
		}
		defer t.close()
		st, err := vaultState(t)
		if err != nil {
			return err
		}
		printVault(st, true)
		return nil
	case "set":
		return cmdVaultSet(args)
	case "release":
		return cmdVaultRelease(args)
	case "clear":
		return cmdVaultClear(args)
	}
	return fmt.Errorf("vault: unknown command %q; use set, release, or clear", sub)
}

func vaultState(t *target) (engine.VaultState, error) {
	if t.daemon != nil {
		return t.daemon.Vault()
	}
	return t.node.VaultState(), nil
}

func cmdVaultSet(args []string) error {
	fs := flag.NewFlagSet("vault set", flag.ContinueOnError)
	keep := fs.Int("keep", 0, "versions kept of each file; 0 keeps every version")
	age := fs.Int("max-age", 0, "days versions are kept; 0 is no age limit")
	maxSize := fs.String("max-size", "", "what the vault may take, such as 50GB; 0 is no size limit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("vault set: unexpected argument %q", fs.Arg(0))
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if len(given) == 0 {
		return errors.New("vault set: give --keep, --max-age, or --max-size")
	}
	t, err := connect("")
	if err != nil {
		return err
	}
	defer t.close()
	st, err := vaultState(t)
	if err != nil {
		return err
	}
	set := st.Limits
	if given["keep"] {
		set.KeepVersions = *keep
	}
	if given["max-age"] {
		set.MaxAgeDays = *age
	}
	if given["max-size"] {
		if set.MaxBytes, err = parseSize(*maxSize); err != nil {
			return fmt.Errorf("vault set: %w", err)
		}
	}
	if err := set.Validate(); err != nil {
		return fmt.Errorf("vault set: %w", err)
	}
	if t.daemon != nil {
		st, err = t.daemon.SetVaultSettings(set)
	} else {
		err = t.node.SetVaultSettings(set)
		st = t.node.VaultState()
	}
	if err != nil {
		return err
	}
	printVault(st, false)
	return nil
}

func cmdVaultRelease(args []string) error {
	fs := flag.NewFlagSet("vault release", flag.ContinueOnError)
	id := fs.String("library", "", "library id; without it, every library")
	if err := fs.Parse(args); err != nil {
		return err
	}
	t, err := connect("")
	if err != nil {
		return err
	}
	defer t.close()
	var n int
	if t.daemon != nil {
		n, err = t.daemon.ReleaseVault(*id)
	} else {
		n, err = t.node.ReleaseVault(*id)
	}
	switch {
	case err != nil:
		return err
	case n == 0:
		fmt.Println("No copies are held.")
	case n == 1:
		fmt.Println("Released 1 copy; the vault's limits apply to it now.")
	default:
		fmt.Printf("Released %d copies; the vault's limits apply to them now.\n", n)
	}
	return nil
}

func cmdVaultClear(args []string) error {
	fs := flag.NewFlagSet("vault clear", flag.ContinueOnError)
	id := fs.String("library", "", "library id; without it, every library and quarantined content")
	days := fs.Int("older-than", -1, "remove copies older than this many days, each file's last copy included")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *days < 0 {
		return errors.New("vault clear: --older-than DAYS is required, 0 or more")
	}
	t, err := connect("")
	if err != nil {
		return err
	}
	defer t.close()
	var c api.Cleared
	if t.daemon != nil {
		c, err = t.daemon.ClearVault(*id, *days)
	} else {
		c.Removed, c.Bytes, err = t.node.ClearVault(*id, time.Now().Add(-config.Days(*days)))
	}
	if err != nil {
		return err
	}
	fmt.Printf("Removed %s (%s).\n", copies(c.Removed), size(c.Bytes))
	return nil
}

// printVault says how much history the vault keeps, and with usage, what
// it holds.
func printVault(st engine.VaultState, usage bool) {
	l := st.Limits
	keep := "every version of each file"
	switch {
	case l.KeepVersions == 1:
		keep = "1 version of each file"
	case l.KeepVersions > 1:
		keep = fmt.Sprintf("%d versions of each file", l.KeepVersions)
	}
	age := "with no age limit"
	switch {
	case l.MaxAgeDays == 1:
		age = "for 1 day"
	case l.MaxAgeDays > 1:
		age = fmt.Sprintf("for %d days", l.MaxAgeDays)
	}
	room := "with no size limit"
	if l.MaxBytes > 0 {
		room = "in up to " + size(l.MaxBytes)
	}
	fmt.Printf("Keeps %s, %s, %s.\n", keep, age, room)
	if !usage {
		return
	}
	u := st.Usage
	line := "Holds " + size(u.Bytes)
	switch {
	case u.Held == 1:
		line += fmt.Sprintf(", of which %s is 1 copy a mass delete left, held until you release it", size(u.HeldBytes))
	case u.Held > 1:
		line += fmt.Sprintf(", of which %s is %d copies mass deletes left, held until you release them", size(u.HeldBytes), u.Held)
	}
	fmt.Println(line + ".")
	if u.Over() {
		fmt.Println("That's over the size limit, because no limit removes a file's last copy or a held copy. " +
			"Raise the limit with synk vault set, or remove copies with synk vault clear or synk vault release.")
	}
}

func copies(n int) string {
	if n == 1 {
		return "1 copy"
	}
	return fmt.Sprintf("%d copies", n)
}

// parseSize reads a size such as 500, 50GB, 1.5 TB, or 10GiB. Units are
// decimal (KB, MB, GB, TB) or binary (KiB, MiB, GiB, TiB), in any case.
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	num := strings.TrimRight(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ ")
	unit := strings.ToLower(strings.TrimSpace(s[len(num):]))
	mult := map[string]float64{
		"": 1, "b": 1,
		"kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12,
		"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40,
	}[unit]
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || mult == 0 || f < 0 || strings.ContainsAny(num, "eE") {
		return 0, fmt.Errorf("%q isn't a size such as 50GB, or 0 for no limit", s)
	}
	n := f * mult
	if n >= math.MaxInt64 {
		return 0, fmt.Errorf("%q is too large", s)
	}
	return int64(n), nil
}
