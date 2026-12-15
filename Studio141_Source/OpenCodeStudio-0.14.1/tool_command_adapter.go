package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/toolengine"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func handleCommand(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	c, id, root, ev, policy := scope.ports.commands, scope.id, scope.root, scope.evidence, scope.policy

	if ev != nil {
		ev.preflight = true
	}
	var a struct {
		Program string
		Args    []string
		Workdir string
		Timeout int
	}
	if e := json.Unmarshal([]byte(call.Arguments), &a); e != nil {
		return legacyError(e)
	}

	if a.Program == "" || len(a.Args) > 100 {
		return legacyError(errors.New("无效命令"))
	}
	command := exec.Command(a.Program, a.Args...)
	if command.Err != nil {
		return legacyError(command.Err)
	}
	resolved := command.Path
	if !filepath.IsAbs(resolved) {
		return legacyError(errors.New("拒绝非绝对可执行路径"))
	}
	workdir := root
	if a.Workdir != "" {
		var e error
		workdir, e = safeProjectPath(root, a.Workdir, false)
		if e != nil {
			return legacyError(e)
		}
		st, e := os.Stat(workdir)
		if e != nil || !st.IsDir() {
			return legacyError(errors.New("invalid workdir"))
		}
	}
	timeout := time.Duration(policy.CommandSeconds) * time.Second
	if a.Timeout > 0 {
		timeout = min(timeout, time.Duration(a.Timeout)*time.Millisecond)
	}
	args, _ := json.Marshal(a.Args)
	if ev != nil {
		ev.preflight = false
	}
	if !c.approve(ctx, id, "run_command", []string{resolved}, "工作目录: "+workdir+"\n参数: "+string(args)+fmt.Sprintf("\n命令超时: %s。命令不受文件工具的路径限制，可能修改系统或访问网络。仅批准可信命令。", timeout)) {
		return studioResult{Text: "用户拒绝或任务取消", Status: toolengine.Denied}
	}
	if ctx.Err() != nil {
		return legacyError(ctx.Err())
	}
	if ev != nil {
		ev.recoveryKey = commandRecoveryIdentity(ev.Tool, resolved, a.Args, workdir)
	}
	runctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runctx, resolved, a.Args...)
	cmd.Dir = workdir
	hideProcess(cmd)
	cmd.WaitDelay = 2 * time.Second
	output := c.newCommandCapture(id)
	cmd.Stdout = output
	cmd.Stderr = output
	e := cmd.Run()
	text := output.finish()
	if ev != nil {
		ev.LogID = output.id
		ev.Captured = output.stored
		ev.Total = output.total
		if cmd.ProcessState != nil {
			code := cmd.ProcessState.ExitCode()
			ev.ExitCode = &code
		}
		if e != nil {
			ev.Status = "failed"
		} else {
			ev.Status = "finished"
			ev.recoveryAliases = freshGoTestAliases(resolved, a.Args, workdir)
		}
	}
	if e != nil {
		return studioResult{Text: "命令失败: " + e.Error() + "\n" + text, Status: toolengine.Failed}
	}
	return successResult("退出码 0\n" + text)
}
