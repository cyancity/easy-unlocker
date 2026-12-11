//go:build windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

// RunWithSecret Windows 版：没有 sh、没有 /dev/fd、cmd.ExtraFiles 也不支持。
// $EASYGET_SECRET_FD 给系统私有临时根内一个挂载文件路径（用完即尽力擦除删除）。
//
// 命令不直接走 cmd /C：<command>：cmd 对 /C 后的整串做引号剥离，
// 只要命令里带引号就会解析错乱。改写进临时 .cmd 批处理文件再执行，
// 内容逐字节保留，语义与 cmd /C 一致（含 &、>> 等）。
func RunWithSecret(command string, secret []byte, item string, envName string) (int, error) {
	return runWithSecret(command, secret, item, envName, "")
}

// RunWithSecretFileMount additionally mounts the secret as a named file inside a
// private temporary directory. The selected env var then carries the file path,
// not the raw value; EASYGET_SECRET_FD remains available for stream-like consumers.
func RunWithSecretFileMount(command string, secret []byte, item string, envName string, mountFilename string) (int, error) {
	if strings.TrimSpace(mountFilename) == "" {
		return 0, errors.New("--mount-as 不能为空")
	}
	return runWithSecret(command, secret, item, envName, mountFilename)
}

func runWithSecret(command string, secret []byte, item string, envName string, mountFilename string) (int, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return 0, errors.New("--exec 的命令不能为空")
	}
	if envName == "" {
		envName = defaultSecretEnvName
	}
	if !envNamePattern.MatchString(envName) {
		return 0, errors.New("--env-name 只能由字母、数字、下划线组成，且不能以数字开头")
	}
	secretEnvValue := string(secret)
	fdPath := secretEnvValue
	if strings.TrimSpace(mountFilename) != "" {
		mounts, err := MountSecrets([]MountedSecret{{Env: envName, Filename: mountFilename, Value: secret}})
		if err != nil {
			return 0, err
		}
		defer mounts.Cleanup()
		secretEnvValue = mounts.Paths[envName]
		fdPath = secretEnvValue
	} else {
		carrier, err := MountSecrets([]MountedSecret{{Env: fdEnvName, Filename: "secret.txt", Value: secret}})
		if err != nil {
			return 0, err
		}
		defer carrier.Cleanup()
		fdPath = carrier.Paths[fdEnvName]
	}

	script, err := commandScript(command)
	if err != nil {
		return 0, err
	}
	defer os.Remove(script)

	cmd := exec.Command("cmd", "/C", script)
	cmd.Env = append(os.Environ(),
		envName+"="+secretEnvValue,
		itemEnvName+"="+item,
		fdEnvName+"="+fdPath,
	)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return runManagedCommand(cmd)
}

// commandScript 把用户命令写进临时 .cmd 文件，返回路径。
// 只装命令文本，不含密钥——密钥经环境变量与 fd 文件交付。
func commandScript(command string) (string, error) {
	root, err := privateTempRoot()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(root, "easyget-*.cmd")
	if err != nil {
		return "", errors.New("无法创建临时命令脚本")
	}
	name := f.Name()
	if _, err := f.WriteString("@echo off\r\n" + command + "\r\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", errors.New("无法写入临时命令脚本")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", errors.New("无法写入临时命令脚本")
	}
	return name, nil
}
