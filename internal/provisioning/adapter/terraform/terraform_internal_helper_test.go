package terraform

import (
	"context"
	"io/fs"
)

func WithTerraformInitFunc(initFunc func(ctx context.Context, configDir string) error) Option {
	return func(t *terraform) {
		t.terraformInitFunc = initFunc
	}
}

func WithTerraformApplyFunc(applyFunc func(ctx context.Context, configDir string) error) Option {
	return func(t *terraform) {
		t.terraformApplyFunc = applyFunc
	}
}

func WithTemplates(templates fs.FS) Option {
	return func(t *terraform) {
		t.templates = templates
	}
}
