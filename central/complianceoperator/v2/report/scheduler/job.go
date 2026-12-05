package scheduler

import (
	"time"

	"github.com/stackrox/rox/pkg/queue"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/sync"
)

// reportJob is a submitted report of one scan configuration.
type reportJob struct {
	scanConfigID   string
	scanConfigName string
	cronTab        string // recurring jobs only, used to detect an edit before execution
	// Recurring jobs capture the tick at fire time; one-shots use their stored trigger time.
	cycleStart time.Time
	// snapshotID identifies a persisted one-shot or on-demand request. Recurrences
	// create their snapshot at execution.
	snapshotID string
}

// jobQueue is a FIFO queue of report jobs that ensures at most one job per scan configuration
// runs at a time: a job whose configuration is already running stays queued until the running
// job completes and the scheduler is re-signaled.
type jobQueue struct {
	mu             sync.Mutex
	queue          *queue.Queue[*reportJob]
	runningConfigs set.StringSet
	snapshots      set.StringSet // outstanding durable requests, queued or running
}

func newJobQueue() *jobQueue {
	return &jobQueue{
		queue:          queue.NewQueue[*reportJob](),
		runningConfigs: set.NewStringSet(),
		snapshots:      set.NewStringSet(),
	}
}

// enqueue adds the job unless the same durable request is already queued or running.
func (q *jobQueue) enqueue(job *reportJob) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if job.snapshotID != "" && !q.snapshots.Add(job.snapshotID) {
		return false
	}
	q.queue.Push(job)
	return true
}

func (q *jobQueue) forgetSnapshot(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapshots.Remove(id)
}

// dequeue removes and returns the first job whose configuration is not running, marking that
// configuration as running. It returns nil when no job is runnable.
func (q *jobQueue) dequeue() *reportJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	job, ok := q.queue.PullWithPred(func(job *reportJob) bool {
		return !q.runningConfigs.Contains(job.scanConfigID)
	})
	if !ok {
		return nil
	}
	q.runningConfigs.Add(job.scanConfigID)
	return job
}

// markDone removes the configuration from the running set, allowing its next queued job to be
// dequeued.
func (q *jobQueue) markDone(scanConfigID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.runningConfigs.Remove(scanConfigID)
}

// Len returns the number of queued jobs. The underlying queue is internally
// synchronized, so no additional locking is needed.
func (q *jobQueue) Len() int {
	return q.queue.Len()
}
