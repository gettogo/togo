import Foundation
import Testing
import TogoKit
@testable import Togo

struct IssueLinkTests {
    private func query(_ url: URL, _ name: String) -> String? {
        URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first { $0.name == name }?.value
    }

    private let secrets = [
        "mac-mini", "tail1234", "100.101.5.7", "jamie", "/Users/jamie/client-portal", "Studio Secret", "fix the login bug",
        "ssh-ed25519", "build.example.com",
    ]

    @Test func issueURLHasNoPersonalData() throws {
        let url = IssueLink.url(
            app: "1.0 (42)", os: "27.2", device: "iPhone",
            helpers: ["0.3.0", "mac-mini/0.2.4", "jamie@100.101.5.7", "/Users/jamie/client-portal", "Studio Secret", "0.3.0 fix the login bug"]
        )
        let text = url.absoluteString
        let versions = try #require(query(url, "versions"))
        for secret in secrets {
            #expect(!text.contains(secret), "url holds \(secret)")
            #expect(!versions.contains(secret), "versions holds \(secret)")
        }
        #expect(!text.contains("/Users"))
        #expect(versions.contains("App 1.0 (42)"))
        #expect(versions.contains("27.2"))
        #expect(versions.contains("0.3.0"))
    }

    @MainActor @Test func appLinksUseTheTogoSite() {
        let issue = IssueLink.url(app: "1.0", os: "27.2", device: "iPhone", helpers: [])
        #expect(issue.absoluteString == "https://togoapp.dev/report?template=bug.yml&title=&versions=App%201.0%2C%20iOS%2027.2%2C%20iPhone%2C%20helper%20none")
        #expect(AboutView.sourceURL.absoluteString == "https://togoapp.dev/source")
        #expect(IssueLink.supportURL.absoluteString == "https://togoapp.dev/support/")
        #expect(HelperProbe.installDocsURL.absoluteString == "https://togoapp.dev/docs/install-helper/")
        for url in [issue, AboutView.sourceURL, IssueLink.supportURL, HelperProbe.installDocsURL] {
            #expect(!url.absoluteString.contains("github.com"))
            #expect(!url.absoluteString.contains("gitlab.com"))
        }
    }

    @Test func versionsRoundTripPercentEncoding() throws {
        let description = "App 1.0 (42), iOS 27.2, iPhone, helper 0.3.0\n50% + & # ? = / café"
        let url = IssueLink.prefilledURL(versions: description)
        let queryString = try #require(URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedQuery)
        #expect(queryString.contains("%0A50%25%20%2B%20%26%20%23%20%3F%20%3D%20%2F%20caf%C3%A9"))
        #expect(query(url, "versions") == description)
    }

    @Test func urlAtTheByteLimitOpensTheIssue() {
        let overhead = IssueLink.prefilledURL(versions: "").absoluteString.utf8.count
        let description = String(repeating: "9", count: IssueLink.maxURLBytes - overhead)
        let url = IssueLink.prefilledURL(versions: description)
        #expect(url.absoluteString.utf8.count == IssueLink.maxURLBytes)
        #expect(query(url, "versions") == description)
    }

    @Test func oversizedEncodedURLUsesSupport() {
        let description = String(repeating: "+", count: 800)
        #expect(description.utf8.count < IssueLink.maxURLBytes)
        #expect(IssueLink.prefilledURL(versions: description).absoluteString == "https://togoapp.dev/support/")
    }

    @Test func longVersionInputsFitInTheIssue() throws {
        let long = String(repeating: "9", count: 5_000)
        let url = IssueLink.url(
            app: long, os: long, device: "iPad", helpers: Array(repeating: long, count: 500)
        )
        let versions = try #require(query(url, "versions"))
        #expect(versions.contains("iPad"))
        #expect(url.absoluteString.utf8.count < IssueLink.maxURLBytes)
    }

    @Test func helperVersionsAreCleanedAndLimited() throws {
        let helpers = (0..<20).map { "0.\($0).0" }
        #expect(IssueLink.cleanHelpers(helpers) == (0..<8).map { "0.\($0).0" })
        #expect(IssueLink.cleanHelpers(["1" + String(repeating: "9", count: 99)]) == ["1" + String(repeating: "9", count: 31)])
        #expect(IssueLink.cleanHelpers(["v1.2.3-rc.1", "1.0 beta", "///", "", "mac-mini", "1.0;rm", "1.0-mac-mini", "jamie"]) == ["v1.2.3-rc.1", "1.0", "1.0"])
    }

    @Test func deviceFamilyOnly() throws {
        for (given, shown) in [("iPhone", "iPhone"), ("iPad", "iPad"), ("iPhone19,4", "iPhone"), ("iPad16,5", "iPad"), ("Jamie's iPhone", "Unknown")] {
            let versions = try #require(query(IssueLink.url(app: "1.0", os: "27.2", device: given, helpers: []), "versions"))
            #expect(versions.contains(", \(shown), "), "\(given)")
            #expect(!versions.contains("19,4"))
            #expect(!versions.contains("Jamie"))
        }
    }

    @Test func personalTextInAppOrOSBecomesUnknown() throws {
        let url = IssueLink.url(app: "Jamie's build", os: "mac-mini", device: "iPhone", helpers: [])
        let versions = try #require(query(url, "versions"))
        #expect(versions == "App unknown, iOS unknown, iPhone, helper none")
    }

    @Test func familyFollowsTheInterfaceIdiom() {
        #expect(IssueLink.family(isPad: true) == "iPad")
        #expect(IssueLink.family(isPad: false) == "iPhone")
    }
}
