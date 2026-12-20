# Template rendered by .github/workflows/release.yml; SHA-256 placeholders are populated per tag.
class Jdi < Formula
  desc "Just Do it! - fast desktop launcher"
  homepage "https://github.com/alexrios/justdoit"
  version "0.1.0"
  license "AGPL-3.0-only"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/alexrios/justdoit/releases/download/v#{version}/jdi-darwin-arm64"
      sha256 "REPLACE_WITH_DARWIN_ARM64_SHA256"
    else
      url "https://github.com/alexrios/justdoit/releases/download/v#{version}/jdi-darwin-amd64"
      sha256 "REPLACE_WITH_DARWIN_AMD64_SHA256"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/alexrios/justdoit/releases/download/v#{version}/jdi-linux-arm64"
      sha256 "REPLACE_WITH_LINUX_ARM64_SHA256"
    elsif Hardware::CPU.intel?
      url "https://github.com/alexrios/justdoit/releases/download/v#{version}/jdi-linux-amd64"
      sha256 "REPLACE_WITH_LINUX_AMD64_SHA256"
    end
  end

  def install
    bin.install Dir["jdi-*"].first => "jdi"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/jdi version")
  end
end
