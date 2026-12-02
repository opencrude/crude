package workspace

import (
	"errors"
	"net/mail"
	"strings"
	"unicode"
)

// GitCommitOptions affects only one reviewed commit. Empty values leave the
// repository's author, signing policy and hooks unchanged.
type GitCommitOptions struct {
	Author, SigningFormat, SigningKey string
	SignOff, SkipHooks                bool
}

// Validate checks literal author and signing fields before showing the review.
func (o GitCommitOptions) Validate() error {
	if o.Author != "" {
		a, err := mail.ParseAddress(o.Author)
		if err != nil || a.Name == "" || !strings.HasSuffix(o.Author, "<"+a.Address+">") || strings.ContainsFunc(o.Author, unicode.IsControl) {
			return errors.New("enter an author as Name <email>")
		}
	}
	switch o.SigningFormat {
	case "", "openpgp", "ssh":
	default:
		return errors.New("choose Git defaults, OpenPGP or SSH signing")
	}
	if strings.ContainsFunc(o.SigningKey, unicode.IsControl) || strings.HasPrefix(o.SigningKey, "-") || o.SigningKey != "" && o.SigningFormat == "" {
		return errors.New("choose a signing method and enter a valid key ID or path")
	}
	return nil
}

func (o GitCommitOptions) arguments(message string) ([]string, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	var args []string
	if o.SigningFormat != "" {
		args = append(args, "-c", "gpg.format="+o.SigningFormat)
	}
	args = append(args, "commit")
	if o.SkipHooks {
		args = append(args, "--no-verify")
	}
	if o.SignOff {
		args = append(args, "--signoff")
	}
	if o.Author != "" {
		args = append(args, "--author="+o.Author)
	}
	if o.SigningFormat != "" {
		arg := "--gpg-sign"
		if o.SigningKey != "" {
			arg += "=" + o.SigningKey
		}
		args = append(args, arg)
	}
	return append(args, "-m", message), nil
}
