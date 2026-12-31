import XCTest
import PersonaMacLoom

@MainActor
final class LatestProjectionTests: XCTestCase {
    /// Holds each computation until the test lets it finish.
    private actor Gate {
        private(set) var started: [Int] = []
        private var allowed: Set<Int> = []

        func pass(_ n: Int) async {
            started.append(n)
            while !allowed.contains(n) { await Task.yield() }
        }

        func allow(_ n: Int) { allowed.insert(n) }
    }

    private final class Delivered { var values: [Int] = [] }

    private func make(_ gate: Gate, _ delivered: Delivered) -> LatestProjection<Int, Int> {
        LatestProjection(compute: { n in
            await gate.pass(n)
            return n * 10
        }, deliver: { delivered.values.append($0) })
    }

    private func start(of n: Int, at gate: Gate) async {
        while await !gate.started.contains(n) { await Task.yield() }
    }

    private func finish(_ projection: LatestProjection<Int, Int>) async {
        while !projection.isIdle { await Task.yield() }
    }

    func testInputsThatArriveMeanwhileBecomeOneAndNoOlderResultFollowsANewer() async {
        let gate = Gate(), delivered = Delivered()
        let projection = make(gate, delivered)
        projection.submit(1)
        await start(of: 1, at: gate)
        for n in 2...5 { projection.submit(n) }
        await gate.allow(5)
        await gate.allow(1)
        await finish(projection)
        XCTAssertEqual(delivered.values, [10, 50])
        let started = await gate.started
        XCTAssertEqual(started, [1, 5])
    }

    func testNothingFromBeforeAResetIsDelivered() async {
        let gate = Gate(), delivered = Delivered()
        let projection = make(gate, delivered)
        projection.submit(1)
        await start(of: 1, at: gate)
        projection.submit(2)
        projection.reset()
        await gate.allow(1)
        await finish(projection)
        XCTAssertEqual(delivered.values, [])

        projection.submit(3)
        await start(of: 3, at: gate)
        projection.reset()
        projection.submit(4)
        await gate.allow(4)
        await gate.allow(3)
        await finish(projection)
        XCTAssertEqual(delivered.values, [40])
    }
}
