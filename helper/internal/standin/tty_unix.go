package standin

import (
	"errors"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

// takeTerminal puts f, a terminal, in raw mode and returns the device's name
// without /dev/ ("ttys012", "pts/3") and a function that restores it.
func takeTerminal(f *os.File) (name string, restore func(), err error) {
	fd := int(f.Fd())
	saved, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	if err != nil {
		return "", nil, err
	}
	// The `tty` tool prints the device of its standard input.
	cmd := exec.Command("tty")
	cmd.Stdin = f
	out, err := cmd.Output()
	dev := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(dev, "/dev/") {
		return "", nil, errors.New("cannot name the terminal")
	}
	raw := *saved
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, ioctlWriteTermios, &raw); err != nil {
		return "", nil, err
	}
	return strings.TrimPrefix(dev, "/dev/"), func() { unix.IoctlSetTermios(fd, ioctlWriteTermios, saved) }, nil
}

// windowSize is the terminal's size; 24 by 80 when it cannot be read.
func windowSize(f *os.File) (rows, cols int) {
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		return 24, 80
	}
	return int(ws.Row), int(ws.Col)
}
