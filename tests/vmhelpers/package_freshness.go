package vmhelpers

import (
	"context"
	"fmt"
	"strings"
	"time"

	v2 "github.com/stackrox/rox/generated/api/v2"
)

// VMImageProbePackage is always installed into StackRox VM scanning
// container-disk images (stackrox/vm-images) specifically so tests can remove
// a known, non-critical package without depending on base-image contents.
const VMImageProbePackage = "bc"

// RemoveGuestRPMPackage erases pkg on the guest with rpm -e --nodeps so
// unactivated VMs (no dnf repos) can still change the live RPM database.
func RemoveGuestRPMPackage(ctx context.Context, virt Virtctl, namespace, vm, pkg string) error {
	return retryOnSSHTransport(ctx, virt.Logf, "remove guest RPM package "+pkg, func(ctx context.Context) error {
		_, stderr, err := runSSHCommandWithFramework(ctx, virt, namespace, vm, sshCommandRunOptions{
			description:            "rpm -e --nodeps " + pkg,
			transportRetryAttempts: rhsmPrecheckSSHRetryThreshold,
		}, "sudo", "rpm", "-e", "--nodeps", pkg)
		if err != nil {
			return fmt.Errorf("rpm -e --nodeps %s: %w: %s", pkg, err, strings.TrimSpace(stderr))
		}
		_, _, qErr := runSSHCommandWithFramework(ctx, virt, namespace, vm, sshCommandRunOptions{
			description:            "rpm -q after erase " + pkg,
			transportRetryAttempts: rhsmPrecheckSSHRetryThreshold,
		}, "rpm", "-q", pkg)
		if qErr == nil {
			return fmt.Errorf("package %s still installed after rpm -e", pkg)
		}
		virt.Logf("removed guest RPM %s on %s/%s", pkg, namespace, vm)
		return nil
	})
}

// WaitForScanMissingComponent polls Central until the named package is absent
// from a scan whose scan_time is later than after.
//
// Check the package even after scan_time advances. The
// first post-removal agent cycle can still observe the pre-removal RPM DB if
// it overlapped the erase, and Sensor needs a scrape after each agent cycle
// before Central's scan_time moves.
func WaitForScanMissingComponent(
	ctx context.Context,
	client v2.VirtualMachineServiceClient,
	opts WaitOptions,
	id, packageName string,
	after time.Time,
) (*v2.VirtualMachine, error) {
	return waitForVMCondition(ctx, client, opts, id,
		fmt.Sprintf("scan missing package %q with scan_time after %s (id=%q)",
			packageName, after.UTC().Format(time.RFC3339), id),
		func(vm *v2.VirtualMachine) (bool, string) {
			scan := vm.GetScan()
			if scan == nil {
				return false, "scan is nil"
			}
			st := scan.GetScanTime()
			if st == nil {
				return false, "scan_time is nil"
			}
			scanTime := st.AsTime()
			if !scanTime.After(after) {
				return false, fmt.Sprintf("scan_time=%s", scanTime.UTC().Format(time.RFC3339))
			}
			for _, c := range scan.GetComponents() {
				if c.GetName() == packageName {
					return false, fmt.Sprintf("package %q still present (components=%d)",
						packageName, len(scan.GetComponents()))
				}
			}
			return true, fmt.Sprintf("package %q gone (components=%d)",
				packageName, len(scan.GetComponents()))
		})
}
