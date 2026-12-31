/// Works something out away from the main actor and hands back only what is still wanted: one computation at a time, and
/// of the inputs that arrive meanwhile only the last. Results therefore come in the order of their inputs, and `reset`
/// drops the one under way, so nothing from before it is delivered after it.
@MainActor
public final class LatestProjection<Input: Sendable, Output> {
    private let compute: @Sendable (Input) async -> sending Output
    private let deliver: @MainActor (Output) -> Void
    private var waiting: Input?
    private var generation = 0
    private var running: Task<Void, Never>?

    public init(compute: @escaping @Sendable (Input) async -> sending Output, deliver: @escaping @MainActor (Output) -> Void) {
        self.compute = compute
        self.deliver = deliver
    }

    public var isIdle: Bool { running == nil }

    public func submit(_ input: Input) {
        waiting = input
        guard running == nil else { return }
        running = Task { await self.drain() }
    }

    public func reset() {
        generation += 1
        waiting = nil
    }

    private func drain() async {
        while let input = waiting {
            waiting = nil
            let started = generation
            let output = await compute(input)
            if started == generation { deliver(output) }
        }
        running = nil
    }
}
