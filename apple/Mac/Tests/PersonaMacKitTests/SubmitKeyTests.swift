import PersonaMacKit
import XCTest

final class SubmitKeyTests: XCTestCase {
    func testOnlyControlOrCommandWithReturnSubmits() {
        for key: UInt16 in [36, 76] {
            XCTAssertTrue(SubmitKey.matches(keyCode: key, modifiers: [.command]))
            XCTAssertTrue(SubmitKey.matches(keyCode: key, modifiers: [.control]))
            XCTAssertFalse(SubmitKey.matches(keyCode: key, modifiers: []))
            XCTAssertFalse(SubmitKey.matches(keyCode: key, modifiers: [.shift]))
            XCTAssertFalse(SubmitKey.matches(keyCode: key, modifiers: [.option]))
            XCTAssertFalse(SubmitKey.matches(keyCode: key, modifiers: [.command, .shift]))
        }
        XCTAssertFalse(SubmitKey.matches(keyCode: 49, modifiers: [.command]))
    }
}
