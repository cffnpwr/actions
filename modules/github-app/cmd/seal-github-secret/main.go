package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/cffnpwr/actions/modules/github-app/internal/gh"
)

const (
	outputDirMode = 0o755
	// 暗号文だけを含みリポジトリにコミットするファイルのため、所有者以外も読める権限にする
	outputFileMode = 0o644
)

// GitHubがsecretの名前に使える文字
var secretNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type options struct {
	repo gh.Repository
	// 空の場合はrepository secretとして暗号化する
	environment string
	name        string
	outputDir   string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	opts, err := parseOptions(os.Args[1:])
	if err != nil {
		return err
	}

	value, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read the secret from the standard input: %v", err)
	}
	// NOTE: ファイルの末尾の改行をsecretの値に含めない
	value = bytes.TrimRight(value, "\r\n")
	if len(value) == 0 {
		return errors.New("the secret read from the standard input is empty")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := gh.NewAPIClient()
	if err != nil {
		return err
	}
	sealed, err := gh.SealSecret(ctx, client, opts.repo, opts.environment, value)
	if err != nil {
		return err
	}

	path := outputPath(opts)
	if err = writeSealedSecret(path, sealed); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "wrote the sealed secret to %s\n", path)
	return nil
}

func parseOptions(args []string) (options, error) {
	fs := flag.NewFlagSet("seal-github-secret", flag.ContinueOnError)
	repoValue := fs.String("repo", "", "repository <owner>/<name> that the secret belongs to")
	environment := fs.String(
		"environment",
		"",
		"environment that the secret belongs to; the secret is a repository secret if omitted",
	)
	name := fs.String("name", "", "name of the secret")
	outputDir := fs.String("output-dir", "", "directory to write the sealed secret under")
	fs.Usage = func() {
		fmt.Fprintln(
			fs.Output(),
			"usage: seal-github-secret --repo <owner>/<name> [--environment <name>] --name <name> --output-dir <path> < <value>",
		)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 || *repoValue == "" || *name == "" || *outputDir == "" {
		fs.Usage()
		return options{}, errors.New(
			"--repo, --name and --output-dir are required and no positional arguments are accepted",
		)
	}
	repo, err := gh.ParseRepository(*repoValue)
	if err != nil {
		return options{}, err
	}
	if err = validateNames(*environment, *name); err != nil {
		return options{}, err
	}
	return options{
		repo:        repo,
		environment: *environment,
		name:        *name,
		outputDir:   *outputDir,
	}, nil
}

func validateNames(environment, name string) error {
	if !secretNamePattern.MatchString(name) {
		return fmt.Errorf("--name must match %s, got %q", secretNamePattern, name)
	}
	// NOTE: environmentの名前を出力先のディレクトリ名に使うため、--output-dirの外を指す名前を拒否
	if strings.ContainsAny(environment, `/\`) || environment == "." || environment == ".." {
		return fmt.Errorf("--environment must not be a path, got %q", environment)
	}
	return nil
}

// repository secretとenvironmentのsecretを、environmentの名前と衝突しないディレクトリに分けて配置する
func outputPath(opts options) string {
	if opts.environment == "" {
		return filepath.Join(opts.outputDir, "repository", opts.name+".json")
	}
	return filepath.Join(opts.outputDir, "environments", opts.environment, opts.name+".json")
}

func writeSealedSecret(path string, sealed gh.SealedSecret) error {
	content, err := json.MarshalIndent(sealed, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the sealed secret: %v", err)
	}
	if err = os.MkdirAll(filepath.Dir(path), outputDirMode); err != nil {
		return fmt.Errorf("create %s: %v", filepath.Dir(path), err)
	}
	if err = os.WriteFile(path, append(content, '\n'), outputFileMode); err != nil {
		return fmt.Errorf("write %s: %v", path, err)
	}
	return nil
}
