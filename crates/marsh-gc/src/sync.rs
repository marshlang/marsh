//! Cooperative Stop-The-World (STW) safepoint coordinator and lock-free
//! Thread-Local Allocation Buffers (TLABs) for multi-threaded execution.

use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Condvar, Mutex};

/// Default TLAB capacity per mutator thread (256 KiB).
pub const DEFAULT_TLAB_SIZE: usize = 256 * 1024;

/// Lock-free bump-pointer allocation buffer owned by a single mutator thread.
#[derive(Debug, Clone, Copy)]
pub struct Tlab {
    base: usize,
    cursor: usize,
    limit: usize,
}

impl Tlab {
    pub fn new(base: usize, capacity: usize) -> Self {
        Self {
            base,
            cursor: base,
            limit: base + capacity,
        }
    }

    pub fn empty() -> Self {
        Self::new(0, 0)
    }

    /// Attempts a lock-free aligned bump allocation from this TLAB.
    #[inline]
    pub fn try_alloc(&mut self, size: usize, align: usize) -> Option<usize> {
        let mask = align.max(1) - 1;
        let aligned = (self.cursor + mask) & !mask;
        let next = aligned.checked_add(size)?;
        if next > self.limit {
            return None;
        }
        self.cursor = next;
        Some(aligned)
    }

    pub fn refill(&mut self, base: usize, capacity: usize) {
        self.base = base;
        self.cursor = base;
        self.limit = base + capacity;
    }

    pub fn used(&self) -> usize {
        self.cursor.saturating_sub(self.base)
    }

    pub fn remaining(&self) -> usize {
        self.limit.saturating_sub(self.cursor)
    }
}

struct ParkState {
    parked: usize,
    epoch: u64,
}

/// Shared coordinator for cooperative Stop-The-World (STW) safepoints.
///
/// The fast path of `safepoint_poll` is a single atomic acquire load.
pub struct SafepointState {
    requested: AtomicBool,
    registered: AtomicUsize,
    park: Mutex<ParkState>,
    all_parked: Condvar,
    resume: Condvar,
}

impl SafepointState {
    pub fn new() -> Arc<Self> {
        Arc::new(Self {
            requested: AtomicBool::new(false),
            registered: AtomicUsize::new(0),
            park: Mutex::new(ParkState { parked: 0, epoch: 0 }),
            all_parked: Condvar::new(),
            resume: Condvar::new(),
        })
    }

    pub fn register_thread(&self) {
        self.registered.fetch_add(1, Ordering::AcqRel);
    }

    pub fn unregister_thread(&self) {
        self.registered.fetch_sub(1, Ordering::AcqRel);
        // Notify collector in case a STW wait is waiting on this thread to exit.
        let _guard = self.park.lock().unwrap();
        self.all_parked.notify_all();
    }

    pub fn registered_threads(&self) -> usize {
        self.registered.load(Ordering::Acquire)
    }

    #[inline]
    pub fn is_requested(&self) -> bool {
        self.requested.load(Ordering::Acquire)
    }

    /// Cooperative safepoint check called by mutator threads at loops, calls, and allocations.
    #[inline]
    pub fn safepoint_poll(&self) {
        if !self.is_requested() {
            return;
        }
        self.park_slow();
    }

    #[cold]
    fn park_slow(&self) {
        let mut guard = self.park.lock().unwrap();
        let my_epoch = guard.epoch;
        guard.parked += 1;
        self.all_parked.notify_all();
        while self.requested.load(Ordering::Acquire) && guard.epoch == my_epoch {
            guard = self.resume.wait(guard).unwrap();
        }
        guard.parked = guard.parked.saturating_sub(1);
    }

    /// Requests all other registered threads to park at their next safepoint.
    pub fn begin_stw(&self) {
        self.requested.store(true, Ordering::Release);
        let mut guard = self.park.lock().unwrap();
        loop {
            let total = self.registered.load(Ordering::Acquire);
            let target = total.saturating_sub(1);
            if guard.parked >= target {
                break;
            }
            guard = self.all_parked.wait(guard).unwrap();
        }
    }

    /// Ends the current STW pause and wakes all parked mutator threads.
    pub fn end_stw(&self) {
        let mut guard = self.park.lock().unwrap();
        self.requested.store(false, Ordering::Release);
        guard.epoch = guard.epoch.wrapping_add(1);
        self.resume.notify_all();
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::AtomicUsize;
    use std::thread;

    #[test]
    fn tlab_bump_alloc_and_refill() {
        let mut tlab = Tlab::new(0x1000, 64);
        assert_eq!(tlab.remaining(), 64);
        let p1 = tlab.try_alloc(12, 8).unwrap();
        assert_eq!(p1, 0x1000);
        let p2 = tlab.try_alloc(8, 8).unwrap();
        assert_eq!(p2, 0x1010);
        assert_eq!(tlab.try_alloc(64, 8), None);
        tlab.refill(0x2000, 128);
        assert_eq!(tlab.remaining(), 128);
        assert_eq!(tlab.try_alloc(16, 8), Some(0x2000));
    }

    #[test]
    fn stw_safepoints_pause_and_resume_threads() {
        let sp = SafepointState::new();
        let completed = Arc::new(AtomicUsize::new(0));
        let mut handles = Vec::new();

        sp.register_thread(); // coordinator thread

        for _ in 0..4 {
            let sp_c = sp.clone();
            let done_c = completed.clone();
            handles.push(thread::spawn(move || {
                sp_c.register_thread();
                let mut tlab = Tlab::new(0, DEFAULT_TLAB_SIZE);
                for i in 0..10_000 {
                    if tlab.try_alloc(64, 8).is_none() {
                        tlab.refill(0, DEFAULT_TLAB_SIZE);
                    }
                    if i % 64 == 0 {
                        sp_c.safepoint_poll();
                    }
                }
                done_c.fetch_add(1, Ordering::Relaxed);
                sp_c.unregister_thread();
            }));
        }

        // Trigger multiple STW cycles while workers are actively looping.
        for _ in 0..3 {
            sp.begin_stw();
            sp.end_stw();
        }

        for h in handles {
            h.join().unwrap();
        }
        sp.unregister_thread();
        assert_eq!(completed.load(Ordering::Relaxed), 4);
        assert_eq!(sp.registered_threads(), 0);
    }
}
