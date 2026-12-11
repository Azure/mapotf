package cmd

import (
	"errors"
	"fmt"
	"github.com/Azure/mapotf/internal/hclengine"
	"github.com/Azure/mapotf/pkg"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/peterh/liner"
	"github.com/spf13/cobra"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"os"
)

func NewDebugCmd() *cobra.Command {
	var tfDir, mptfDir string
	debugCmd := &cobra.Command{
		Use:   "debug",
		Short: "Start REPL mode, mapotf debug --mptf-dir [path to config files]",
		FParseErrWhitelist: cobra.FParseErrWhitelist{
			UnknownFlags: true,
		},
		RunE: replFunc(&tfDir, &mptfDir),
	}
	pwd, err := os.Getwd()
	if err != nil {
		panic(fmt.Sprintf("error on getting working dir:%s", err.Error()))
	}
	debugCmd.Flags().StringVar(&tfDir, "tf-dir", pwd, "Terraform directory")
	debugCmd.Flags().StringVar(&mptfDir, "mptf-dir", "", "MPTF directory, you can assign only one mptf-dir for debug command")
	err = debugCmd.MarkFlagRequired("mptf-dir")
	if err != nil {
		panic(err)
	}
	return debugCmd
}

func replFunc(tfDir, mptfDir *string) func(c *cobra.Command, args []string) error {
	return func(c *cobra.Command, args []string) error {
		varFlags, err := varFlags(os.Args)
		if err != nil {
			return err
		}
		localizedDir, dispose, err := localizeConfigFolder(*mptfDir, c.Context())
		if err != nil {
			return err
		}
		if dispose != nil {
			defer dispose()
		}
		hclBlocks, err := pkg.LoadMPTFHclBlocks(false, localizedDir)
		if err != nil {
			return err
		}
		mod, err := pkg.NewTerraformModuleRef(*tfDir, "", "", "")
		if cf.testFile != "" {
			mod, err = pkg.NewTerraformTestFileRef(*tfDir, cf.testFile)
		}
		if err != nil {
			return err
		}
		cfg, err := pkg.NewMetaProgrammingTFConfig(mod, nil, hclBlocks, varFlags, c.Context())
		if err != nil {
			return err
		}
		_, err = pkg.RunMetaProgrammingTFPlan(cfg)
		if err != nil {
			return err
		}
		if cf.debugEval != "" {
			expression, diag := hclsyntax.ParseExpression([]byte(cf.debugEval), "debug-eval.hcl", hcl.InitialPos)
			if diag.HasErrors() {
				return diag
			}
			value, diag := expression.Value(cfg.EvalContext())
			if diag.HasErrors() {
				return diag
			}
			result, err := ctyjson.Marshal(value, value.Type())
			if err != nil {
				return fmt.Errorf("cannot encode debug result as JSON: %w", err)
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), string(result))
			return err
		}
		line := liner.NewLiner()
		defer func() {
			_ = line.Close()
		}()

		line.SetCtrlCAborts(true)
		fmt.Println("Entering debuging mode, press `quit` or `exit` or Ctrl+C to quit.")

		for {
			if input, err := line.Prompt("debug> "); err == nil {
				if input == "quit" || input == "exit" {
					return nil
				}
				line.AppendHistory(input)
				expression, diag := hclsyntax.ParseExpression([]byte(input), "repl.hcl", hcl.InitialPos)
				if diag.HasErrors() {
					fmt.Printf("%s\n", diag.Error())
					continue
				}
				value, diag := expression.Value(cfg.EvalContext())
				if diag.HasErrors() {
					fmt.Printf("%s\n", diag.Error())
					continue
				}
				fmt.Println(hclengine.CtyValueToString(value))
			} else if errors.Is(err, liner.ErrPromptAborted) {
				fmt.Println("Aborted")
				break
			} else {
				fmt.Println("Error reading line: ", err)
				break
			}
		}

		return nil
	}
}

func init() {
	rootCmd.AddCommand(NewDebugCmd())
}
