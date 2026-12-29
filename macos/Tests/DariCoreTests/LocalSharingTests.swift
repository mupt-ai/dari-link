import DariCore
import Foundation
import Testing

private func link(gateway: String = "running", paused: Bool = false, paired: Bool = true,
                  email: String = "test@example.com") throws -> LinkStatus {
    let json = """
    {"device":{"id":"fixture","name":"Mac"},"paired":\(paired),"user_email":"\(email)",
     "gateway":"\(gateway)","paused":\(paused),"relay":"off","plans":[]}
    """
    return try JSONDecoder().decode(LinkStatus.self, from: Data(json.utf8))
}

@Test(arguments: [true, false]) func upgradePreservesLocalSwitch(enabled: Bool) throws {
    let suite = UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    let status = try link()
    let before = LocalSharing(defaults: defaults)
    #expect(before.resume(for: status) == nil)
    before.enable("fixture-model", for: status)
    if !enabled { before.disable() }

    let after = LocalSharing(defaults: try #require(UserDefaults(suiteName: suite)))
    #expect(try after.resume(for: link(gateway: "stopped")) == nil)
    #expect(try after.resume(for: link(paused: true)) == nil)
    #expect(after.resume(for: status) == (enabled ? "fixture-model" : nil))
    #expect(after.resume(for: status) == nil)
    #expect(after.enabled == enabled)
}

@Test func localSharingDoesNotFollowAnotherAccount() throws {
    let suite = UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    let nameless = try link(email: "")
    LocalSharing(defaults: defaults).enable("fixture-model", for: nameless)
    #expect(LocalSharing(defaults: defaults).resume(for: nameless) == nil)
    LocalSharing(defaults: defaults).enable("fixture-model", for: try link())
    #expect(LocalSharing(defaults: defaults).model == "fixture-model")
    #expect(try LocalSharing(defaults: defaults).resume(for: link()) == "fixture-model")
    for status in try [link(paired: false), nameless, link(email: "other@example.com")] {
        LocalSharing(defaults: defaults).enable("fixture-model", for: try link())
        let next = LocalSharing(defaults: defaults)
        #expect(next.resume(for: status) == nil)
        #expect(!next.enabled)
    }
}
