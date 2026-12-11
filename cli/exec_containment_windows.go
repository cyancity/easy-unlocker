//go:build windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createSuspended = 0x00000004

type jobObjectContainment struct {
	job     windows.Handle
	process *os.Process
	closed  bool
}

func prepareProcessContainment(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
}

func attachProcessContainment(cmd *exec.Cmd) (processContainment, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, errors.New("无法创建进程回收 Job Object")
	}
	containment := &jobObjectContainment{job: job, process: cmd.Process}
	fail := func(err error) (processContainment, error) {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ret, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); ret == 0 || err != nil {
		return fail(errors.New("无法配置进程回收 Job Object"))
	}
	processHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fail(errors.New("无法打开子进程句柄"))
	}
	err = windows.AssignProcessToJobObject(job, processHandle)
	_ = windows.CloseHandle(processHandle)
	if err != nil {
		return fail(errors.New("无法把子进程装入 Job Object"))
	}
	if err := resumeSuspendedMainThread(uint32(cmd.Process.Pid)); err != nil {
		return fail(errors.New("无法恢复 Job Object 子进程"))
	}
	return containment, nil
}

func resumeSuspendedMainThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		_, resumeErr := windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		return resumeErr
	}
	return errors.New("main thread not found")
}

type jobObjectBasicProcessIDList struct {
	NumberOfAssignedProcesses uint32
	NumberOfProcessIdsInList  uint32
	ProcessIDList             [512]uintptr
}

func waitForJobObjectEmpty(job windows.Handle, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var list jobObjectBasicProcessIDList
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil); err == nil && list.NumberOfAssignedProcesses == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (c *jobObjectContainment) forward(os.Signal) {}

func (c *jobObjectContainment) kill() {
	if c == nil || c.job == 0 {
		return
	}
	if err := windows.TerminateJobObject(c.job, 1); err != nil && c.process != nil {
		_ = c.process.Kill()
	}
}

func (c *jobObjectContainment) close() {
	if c == nil || c.closed || c.job == 0 {
		return
	}
	c.closed = true
	_ = windows.TerminateJobObject(c.job, 1)
	waitForJobObjectEmpty(c.job, 2*time.Second)
	_ = windows.CloseHandle(c.job)
}
