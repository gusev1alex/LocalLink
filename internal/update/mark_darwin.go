package update

import (
	"fmt"
	"os/exec"
	"time"
)

func markInternet(path string) error {
	return exec.Command("/usr/bin/xattr", "-w", "com.apple.quarantine", fmt.Sprintf("0083;%x;LocalLink;", time.Now().Unix()), path).Run()
}
