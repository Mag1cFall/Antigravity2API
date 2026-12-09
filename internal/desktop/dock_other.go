//go:build desktop && !darwin

package desktop

// setDockIcon 在 macOS 以外的系统上没有 Dock 图标
func setDockIcon(bool) {}

// activateApp 在 macOS 以外的系统上由窗口的 Focus 完成
func activateApp() {}
