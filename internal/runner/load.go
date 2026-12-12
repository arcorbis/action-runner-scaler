package runner

// Load is the load of the machine that runs the runners.
type Load struct {
	// Average is the load average over one minute.
	Average float64
	// AvailableMiB is the memory available to new processes, in MiB.
	AvailableMiB int
}
