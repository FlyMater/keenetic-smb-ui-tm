//go:build !linux

package timemachine

import "context"

func (USBFormatter) Inventory(context.Context) (FormatInventory, error) {
	return FormatInventory{}, errPlatform
}

func (USBFormatter) Prepare(context.Context, FormatTarget, FormatProtection) (FormatPlan, error) {
	return FormatPlan{}, errPlatform
}

func (USBFormatter) Format(context.Context, FormatTarget, FormatProtection, FormatPlan, FormatProgress) (FormatResult, error) {
	return FormatResult{}, errPlatform
}

func (FormatResult) Matches(Volume) bool { return false }

func (FormatResult) NotifyMountManager() error { return errPlatform }

func (FormatResult) VerifyFormattedVolume(context.Context) error { return errPlatform }

func (FormatResult) MountFormattedVolume(context.Context) error { return errPlatform }

func (FormatPlan) DetachFormattedMounts() (func(context.Context) error, error) { return nil, nil }
