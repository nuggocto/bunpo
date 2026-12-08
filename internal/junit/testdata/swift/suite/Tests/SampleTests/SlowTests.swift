import Foundation
import Testing

@Suite struct SlowTests {
    @Test func waits() {
        Thread.sleep(forTimeInterval: 0.15)
    }
}
