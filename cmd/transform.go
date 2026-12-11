package cmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/Azure/mapotf/internal/hclengine"
	"github.com/Azure/mapotf/pkg"
	"github.com/Azure/mapotf/pkg/backup"
	"github.com/Azure/mapotf/pkg/terraform"
	"github.com/spf13/cobra"
	"os"
	"path/filepath"
)

func NewTransformCmd() *cobra.Command {
	recursive := false
	keepAdjacentBlocks := false

	transformCmd := &cobra.Command{
		Use:   "transform",
		Short: "Apply the transforms, mapotf transform [-r] [--keep-adjacent-blocks] --tf-dir [] --mptf-dir  [path to config files], support mutilple mptf dirs",
		FParseErrWhitelist: cobra.FParseErrWhitelist{
			UnknownFlags: true,
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			terraform.SetNormalizeOptions(terraform.NormalizeOptions{
				KeepAdjacentSameKindUnlabeledBlocks: keepAdjacentBlocks,
			})
			restores, err := transform(recursive, cmd.Context())
			if err != nil {
				return errors.Join(err, runRestoreCallbacks(restores))
			}
			return nil
		},
	}

	transformCmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Apply transforms to all modules or not, default to the root module only.")
	transformCmd.Flags().BoolVar(&keepAdjacentBlocks, "keep-adjacent-blocks", false, "Keep adjacent unlabeled same-kind root blocks (e.g. two `locals {}` or two `moved {}` blocks) on directly consecutive lines with no blank line between them. Labeled blocks such as `variable \"x\" {}` or `resource \"t\" \"n\" {}` are unaffected and always get a blank line between siblings. Off by default: every pair of root blocks is separated by exactly one blank line.")
	return transformCmd
}

func transform(recursive bool, ctx context.Context) ([]func() error, error) {
	if cf.testFile != "" && recursive {
		return nil, fmt.Errorf("--test-file cannot be combined with --recursive")
	}
	var restore []func() error
	varFlags, err := varFlags(os.Args)
	if err != nil {
		return nil, err
	}
	rootMod, err := pkg.NewTerraformRootModuleRef(cf.tfDir)
	if cf.testFile != "" {
		rootMod, err = pkg.NewTerraformTestFileRef(cf.tfDir, cf.testFile)
	}
	if err != nil {
		return nil, err
	}
	moduleRefs := []*pkg.TerraformModuleRef{
		rootMod,
	}
	if recursive {
		modulePaths, err := pkg.ModuleRefs(cf.tfDir)
		if err != nil {
			return nil, err
		}
		moduleRefs = modulePaths
	}
	for _, moduleRef := range moduleRefs {
		d := moduleRef
		if d.TestFile != "" {
			path := filepath.Join(d.AbsDir, d.TestFile)
			if err := backup.BackupFile(path); err != nil {
				return restore, err
			}
			restore = append(restore, func() error {
				return backup.ResetFile(path)
			})
			continue
		}
		err = backup.BackupFolder(d.AbsDir)
		restore = append(restore, func() error {
			return backup.Reset(d.AbsDir)
		})
		if err != nil {
			return restore, err
		}
	}
	var mptfDirs []string
	for _, dir := range cf.mptfDirs {
		localizedDir, dispose, err := localizeConfigFolder(dir, ctx)
		if err != nil {
			return restore, err
		}
		if dispose != nil {
			defer dispose()
		}
		mptfDirs = append(mptfDirs, localizedDir)
	}
	for _, mptfDir := range mptfDirs {
		for _, tfDir := range moduleRefs {
			hclBlocks, err := pkg.LoadMPTFHclBlocks(false, mptfDir)
			if err != nil {
				return restore, err
			}
			err = applyTransform(tfDir, hclBlocks, varFlags, ctx)
			if err != nil {
				return restore, err
			}
		}
	}
	fmt.Println("Transforms applied successfully.")
	return restore, nil
}

func runRestoreCallbacks(restores []func() error) error {
	var restoreErrors []error
	for i := len(restores) - 1; i >= 0; i-- {
		if err := restores[i](); err != nil {
			restoreErrors = append(restoreErrors, err)
		}
	}
	return errors.Join(restoreErrors...)
}

func applyTransform(m *pkg.TerraformModuleRef, hclBlocks []*hclengine.HclBlock, varFlags []hclengine.CliFlagAssignedVariables, ctx context.Context) error {
	cfg, err := pkg.NewMetaProgrammingTFConfig(m, &cf.tfDir, hclBlocks, varFlags, ctx)
	if err != nil {
		return err
	}
	plan, err := pkg.RunMetaProgrammingTFPlan(cfg)
	if err != nil {
		return err
	}
	if len(plan.Transforms) == 0 {
		fmt.Println("No transforms to apply.")
		return nil
	}
	fmt.Println(plan.String())
	err = plan.Apply()
	if err != nil {
		return fmt.Errorf("error applying plan: %s", err.Error())
	}
	return nil
}

func init() {
	rootCmd.AddCommand(NewTransformCmd())
}
