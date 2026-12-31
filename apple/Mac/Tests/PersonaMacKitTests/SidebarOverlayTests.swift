import PersonaMacKit
import XCTest

final class SidebarOverlayTests: XCTestCase {
    func testAClickBesideTheSidebarClosesWhatFloatsOverIt() {
        XCTAssertTrue(SidebarOverlay.closes(open: true, clickInSidebar: false))
        XCTAssertFalse(SidebarOverlay.closes(open: true, clickInSidebar: true), "the sidebar's own scrim takes it")
        XCTAssertFalse(SidebarOverlay.closes(open: false, clickInSidebar: false))
    }
}
