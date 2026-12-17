package entry

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/genai-io/san/internal/remote"
	_ "github.com/genai-io/san/internal/tool/register"
	"github.com/spf13/cobra"
)

func defaultComputerName() string {
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return strings.TrimSpace(host)
	}
	return "omnia"
}

func localRemoteInfo(name string) remote.LocalInfo {
	if strings.TrimSpace(name) == "" {
		name = defaultComputerName()
	}
	cwd, _ := os.Getwd()
	return remote.LocalInfo{
		Name:         name,
		Platform:     runtime.GOOS,
		Architecture: runtime.GOARCH,
		CWD:          cwd,
		Version:      version,
	}
}

func init() {
	rootCmd.AddCommand(serveCmd)
}

var (
	serveName        string
	serveBind        string
	servePort        int
	serveNoDiscovery bool
	serveCodeName    string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Run a serverless pairing host and print a pairing code",
	Long: `Run the Omnia pairing host on this computer.

The host serves only local WebRTC signaling. The two computers connect directly
peer-to-peer with Google STUN servers; no cloud relay or account is involved.
While the host is running, its built-in tools can be invoked by a paired
computer, and any paired computer's tools can be used from this computer's
Omnia session.

The command prints a single-use pairing code formatted XXXXXX-XX (and an
address#code pairing string for networks where local discovery is unavailable).
On the other computer, open Omnia Build and enter the code in the /pair card.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer cancel()

		info := localRemoteInfo(serveName)
		opts := remote.HostOptions{
			Info:         info,
			Bind:         serveBind,
			Port:         servePort,
			PairingsFile: remote.DefaultPairingsFile(),
			PairedFile:   remote.DefaultPairedFile(),
			OnChange: func(computers []remote.Computer) {
				if len(computers) == 0 {
					fmt.Println("No remote computers connected.")
					return
				}
				names := make([]string, 0, len(computers))
				for _, computer := range computers {
					label := computer.Name
					if label == "" {
						label = computer.ID
					}
					if computer.Platform != "" {
						label += " (" + computer.Platform + ")"
					}
					names = append(names, label)
				}
				fmt.Println("Connected computers:", strings.Join(names, ", "))
			},
		}
		if serveNoDiscovery {
			opts.DiscoveryPort = -1
		}
		host, err := remote.StartHost(opts)
		if err != nil {
			return err
		}
		defer func() { _ = host.Close() }()

		codeName := serveCodeName
		if strings.TrimSpace(codeName) == "" {
			codeName = info.Name
		}
		fmt.Printf("Omnia remote host: %s (%s/%s)\n", info.Name, info.Platform, info.Architecture)
		fmt.Printf("Signaling:          %s\n", host.URL())
		fmt.Println("Transport:          WebRTC data channel over Google STUN (serverless P2P)")
		issueCode := func() string {
			offer, value, err := host.CreatePairingCode(codeName)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Failed to create pairing code:", err)
				return ""
			}
			fmt.Println()
			fmt.Printf("Pairing code:       %s\n", offer.Code)
			fmt.Printf("Pairing string:     %s\n", value)
			fmt.Println("On the other computer, open Omnia Build and enter this code in the /pair card:")
			fmt.Printf("  /pair %s\n", offer.Code)
			fmt.Printf("  (or /pair %s when local discovery is unavailable)\n", value)
			fmt.Println("The code is single use and expires in 10 minutes.")
			return offer.Code
		}
		currentCode := issueCode()
		fmt.Println("\nWaiting for computers to pair… Press Ctrl+C to stop.")

		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				if currentCode == "" {
					currentCode = issueCode()
					continue
				}
				active := false
				for _, offer := range host.Pairings() {
					if offer.Code == currentCode {
						active = true
						break
					}
				}
				if !active {
					currentCode = issueCode()
				}
			}
		}
	},
}

func init() {
	serveCmd.Flags().StringVar(&serveName, "name", "", "Computer name advertised to paired computers")
	serveCmd.Flags().StringVar(&serveBind, "bind", "0.0.0.0", "Address for the local WebRTC signaling listener")
	serveCmd.Flags().IntVar(&servePort, "port", 39577, "Signaling port (0 picks a free port)")
	serveCmd.Flags().BoolVar(&serveNoDiscovery, "no-discovery", false, "Disable UDP local-network pairing discovery")
	serveCmd.Flags().StringVar(&serveCodeName, "code-name", "", "Optional label stored with generated pairing codes")
}
