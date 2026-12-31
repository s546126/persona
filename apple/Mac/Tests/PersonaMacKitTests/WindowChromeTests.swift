import PersonaMacKit
import XCTest

final class WindowChromeTests: XCTestCase {
    func testOnlyAPageUnderTheTrafficLightsMakesRoomForThem() {
        let shown = WindowChrome(sidebarHidden: false, fullScreen: false, pairing: false)
        XCTAssertEqual([shown.pageInset, shown.sidebarInset], [0, 22])
        XCTAssertFalse(shown.showsSidebarButton)

        let hidden = WindowChrome(sidebarHidden: true, fullScreen: false, pairing: false)
        XCTAssertEqual(hidden.pageInset, 28)
        XCTAssertTrue(hidden.showsSidebarButton)

        let full = WindowChrome(sidebarHidden: true, fullScreen: true, pairing: false)
        XCTAssertEqual([full.pageInset, full.sidebarInset], [0, 0])
        XCTAssertTrue(full.showsSidebarButton, "the title bar brings the button along in full screen")
    }

    func testPairingHasNoSidebarToShow() {
        let pairing = WindowChrome(sidebarHidden: true, fullScreen: false, pairing: true)
        XCTAssertEqual(pairing.pageInset, 28)
        XCTAssertFalse(pairing.showsSidebarButton)
    }

    func testADoubleClickDoesWhatTheSystemIsSetTo() {
        XCTAssertEqual(TitleBarDoubleClick(setting: nil), .zoom)
        XCTAssertEqual(TitleBarDoubleClick(setting: "Maximize"), .zoom)
        XCTAssertEqual(TitleBarDoubleClick(setting: "Fill"), .zoom)
        XCTAssertEqual(TitleBarDoubleClick(setting: "Minimize"), .minimize)
        XCTAssertEqual(TitleBarDoubleClick(setting: "None"), .nothing)
    }
}
