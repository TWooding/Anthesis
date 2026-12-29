package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/agent"
	"github.com/twooding/anthesis/internal/config"
)

var (
	agentSource               string
	agentRef                  string
	agentPath                 string
	agentStateFile            string
	agentInterval             time.Duration
	agentDriftInterval        time.Duration
	agentGitUsername          string
	agentGitTokenFile         string
	agentSSHKeyFile           string
	agentSSHKeyPassphraseFile string
	agentKnownHostsFile       string
	agentCAFile               string
	agentOnce                 bool
)

var agentCmd = &cobra.Command{
	Use:   "agent",
	Short: "Run Anthesis in agent mode (pull)",
	Long: `Starts the Anthesis agent which watches a source for a new revision and
applies it to the local system. Sources can be a local file, an HTTPS URL, or a
git repository ref (git+https:// or git+ssh://) with --ref and --path. The agent
records the last converged revision in a state file and periodically repairs drift.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAgent(cmd.Context())
	},
}

func init() {
	rootCmd.AddCommand(agentCmd)
	agentCmd.Flags().StringVar(&agentSource, "source", "", "Source URL or file path for the playbook (required)")
	agentCmd.Flags().DurationVar(&agentInterval, "interval", 5*time.Minute, "Polling/reconciliation interval")
	agentCmd.Flags().DurationVar(&agentDriftInterval, "drift-interval", 0, "Drift reconciliation interval (defaults to --interval)")
	agentCmd.Flags().StringVar(&agentStateFile, "state-file", "", "Path to the agent state file (default ~/.anthesis/agent-state.json)")
	agentCmd.Flags().StringVar(&agentRef, "ref", "", "Full git ref to track, e.g. refs/heads/main (git sources only)")
	agentCmd.Flags().StringVar(&agentPath, "path", "", "Playbook path inside the git repository (git sources only)")
	agentCmd.Flags().StringVar(&agentGitUsername, "git-username", "x-access-token", "Username for git HTTPS token authentication")
	agentCmd.Flags().StringVar(&agentGitTokenFile, "git-token-file", "", "File containing a git HTTPS token (default $CREDENTIALS_DIRECTORY/git-token or ANTHESIS_AGENT_GIT_TOKEN)")
	agentCmd.Flags().StringVar(&agentSSHKeyFile, "ssh-key-file", "", "SSH deploy key file for git+ssh sources (default $CREDENTIALS_DIRECTORY/git-ssh-key)")
	agentCmd.Flags().StringVar(&agentSSHKeyPassphraseFile, "ssh-key-passphrase-file", "", "File containing the SSH key passphrase (default $CREDENTIALS_DIRECTORY/git-ssh-key-passphrase or ANTHESIS_AGENT_SSH_KEY_PASSPHRASE)")
	agentCmd.Flags().StringVar(&agentKnownHostsFile, "known-hosts-file", "", "Pinned known_hosts file (required for git+ssh sources)")
	agentCmd.Flags().StringVar(&agentCAFile, "ca-file", "", "Additional CA certificate bundle (PEM) for git HTTPS sources")
	agentCmd.Flags().BoolVar(&agentOnce, "once", false, "Run one reconcile cycle and exit")
	_ = agentCmd.MarkFlagRequired("source") // cannot fail: flag defined above
}

func runAgent(ctx context.Context) error {
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()

	statePath := agentStateFile
	if statePath == "" {
		dir, err := config.DataDir()
		if err != nil {
			return err
		}
		statePath = filepath.Join(dir, "agent-state.json")
	}

	src, err := agent.NewSource(agent.SourceConfig{
		URL:                  agentSource,
		Ref:                  agentRef,
		Path:                 agentPath,
		GitUsername:          agentGitUsername,
		TokenFile:            agentGitTokenFile,
		SSHKeyFile:           agentSSHKeyFile,
		SSHKeyPassphraseFile: agentSSHKeyPassphraseFile,
		KnownHostsFile:       agentKnownHostsFile,
		CAFile:               agentCAFile,
	})
	if err != nil {
		return err
	}

	// Non-interactive: the agent runs unattended (service/daemon) and must never prompt
	executor, err := appContainer.CreateExecutor(false)
	if err != nil {
		return fmt.Errorf("create executor: %w", err)
	}

	a, err := agent.New(agent.Options{
		Source:           src,
		Interval:         agentInterval,
		DriftInterval:    agentDriftInterval,
		StatePath:        statePath,
		InventoryManager: invMgr,
		Executor:         executor,
		Logger:           log,
	})
	if err != nil {
		return err
	}

	log.Info("Initializing Agent Mode", "source", src.Describe())
	if agentOnce {
		return a.RunOnce(ctx)
	}
	return a.Start(ctx)
}
