package git

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// ErrElsewhere says that a repository leads to another place than the only one that
// it may reach.
var ErrElsewhere = errors.New("this repository does not lead only to the one on GitHub that it is linked to")

var (
	// Only GitHub itself, or a name for it in the settings of ssh. That has no dot
	// after github.com, or it would be the name of somebody else.
	justGitHub = regexp.MustCompile(`(?i)^(?:(?:https|ssh)://(?:[^/@\s]+@)?(?:www\.|ssh\.)?github\.com(?:-[\w-]+)?(?::\d+)?/|(?:[^/@:\s]+@)?github\.com(?:-[\w-]+)?:/?)([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)
	ownerName  = regexp.MustCompile(`^([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)
	remoteName = regexp.MustCompile(`^\w[\w.-]*$`)
)

// RepoAt gives the repository that an address surely leads to, as owner/name, or
// nothing. Web is where the repositories are, if that is not GitHub itself.
func RepoAt(address, web string) string {
	if rest, ok := strings.CutPrefix(address, web+"/"); ok && web != "" {
		if m := ownerName.FindStringSubmatch(rest); m != nil {
			return m[1]
		}
		return ""
	}
	if m := justGitHub.FindStringSubmatch(address); m != nil {
		return m[1]
	}
	return ""
}

// Leads gives the one repository on GitHub that a remote leads to, for getting and
// for pushing: as it is written, which is what Push goes by, and as git reads it. It
// is an error if there is no such remote, if any of its addresses leads elsewhere, or
// if git cannot tell.
func Leads(ctx context.Context, dir, remote, web string) (repo string, err error) {
	if !remoteName.MatchString(remote) {
		return "", ErrElsewhere
	}
	all := []string{}
	written, err := run(ctx, dir, "config", "--get-regexp", `^remote\.`+regexp.QuoteMeta(remote)+`\.(url|pushurl)$`)
	if err != nil {
		return "", err
	}
	for l := range strings.Lines(written) {
		_, address, _ := strings.Cut(strings.TrimSpace(l), " ")
		all = append(all, address)
	}
	for _, how := range [][]string{{"--all"}, {"--push", "--all"}} {
		read, err := run(ctx, dir, append(append([]string{"remote", "get-url"}, how...), "--", remote)...)
		if err != nil {
			return "", err
		}
		all = append(all, strings.Split(read, "\n")...)
	}
	for _, address := range all {
		at := RepoAt(strings.TrimSpace(address), web)
		if at == "" || repo != "" && !strings.EqualFold(at, repo) {
			return "", ErrElsewhere
		}
		repo = at
	}
	return repo, nil
}

// PushOnly is Push for a folder that may reach one repository on GitHub. It looks at
// the same addresses that it then uses, so a change in between goes nowhere.
func PushOnly(ctx context.Context, folder, branch, repo, web, token string) (string, error) {
	return push(ctx, folder, branch, token, func(addresses []string) error {
		if slices.ContainsFunc(addresses, func(x string) bool { return !strings.EqualFold(RepoAt(x, web), repo) }) {
			return ErrElsewhere
		}
		return nil
	})
}
