import Foundation
import LoomCore
import XCTest
@testable import PersonaMacLoom

final class SessionTerminalTests: XCTestCase {
    private func canShow(_ fields: String, id: String = "s", machine: String = "m") throws -> Bool {
        let rows = try XCTUnwrap(ValueJSON.value(data: Data(#"[{"machine_id":"m","session_id":"s",\#(fields)}]"#.utf8)).asList)
        return SessionTerminal.canShow(rows, machineID: machine, sessionID: id)
    }

    func testARunningSessionShowsItsTerminalWhenItsSourceAllowsOne() throws {
        XCTAssertTrue(try canShow(#""state":"idle""#), "an older node's row says nothing and may do everything")
        XCTAssertTrue(try canShow(#""state":"working","capabilities":{"read":true,"send":true,"terminal":true}"#))
        XCTAssertFalse(try canShow(#""state":"working","capabilities":{"read":true,"send":true,"terminal":false}"#))
        XCTAssertFalse(try canShow(#""state":"idle","source_kind":"runtime""#), "another source without capabilities has none")
        XCTAssertFalse(try canShow(#""state":"idle","deleted":true"#))
    }

    func testAnOfflineSessionShowsItsTerminalOnlyAsAStoppedAgent() throws {
        XCTAssertFalse(try canShow(#""state":"offline","status":"offline""#))
        XCTAssertFalse(try canShow(#""state":"idle","view":{"phase":"idle","reason":{"kind":"not_running"}}"#), "the hub's view decides")
        XCTAssertTrue(try canShow(#""state":"offline","status":"offline","capabilities":{"read":true,"terminal":true}"#))
        XCTAssertTrue(try canShow(#""state":"offline","status":"interrupted","source_kind":"codex_history","capabilities":{"read":true,"terminal":true}"#))
        XCTAssertFalse(try canShow(#""state":"offline","status":"offline","capabilities":{"read":true,"send":true,"terminal":true}"#))
    }

    func testASessionTheListDoesNotHoldHasNone() throws {
        XCTAssertFalse(try canShow(#""state":"idle""#, id: "other"))
        XCTAssertFalse(try canShow(#""state":"idle""#, machine: "other"))
        XCTAssertFalse(SessionTerminal.canShow([], machineID: "m", sessionID: nil))
    }
}
