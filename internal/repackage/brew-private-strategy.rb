# Download strategy for private buildhost projects. It sends the credential the
# user already gave git for the authenticated tap, or HOMEBREW_BUILDHOST_TOKEN
# when that is set, as the Authorization header of the download request.
# buildhost redirects a private download with a short-lived signed token in the
# Location, so the followed redirect needs no header.
require "uri"
unless defined?(BuildhostCurlDownloadStrategy)
  class BuildhostCurlDownloadStrategy < CompressedCurlDownloadStrategy
    def initialize(url, name, version, **meta)
      @buildhost_tap = BuildhostCurlDownloadStrategy.tap_url(url)
      @buildhost_authorization = BuildhostCurlDownloadStrategy.authorization(@buildhost_tap)
      if @buildhost_authorization
        meta = meta.merge(headers: Array(meta[:headers]) + [@buildhost_authorization])
      end
      super(url, name, version, **meta)
    end

    def fetch(timeout: nil)
      unless @buildhost_authorization
        raise "No buildhost credential for #{@buildhost_tap}. Give git the token for the tap, " \
              "as the buildhost docs show: git config --global " \
              "\"http.#{File.dirname(@buildhost_tap)}/.extraHeader\" " \
              "\"Authorization: Basic <base64 of x:TOKEN>\". Or export HOMEBREW_BUILDHOST_TOKEN. Then retry."
      end
      super
    end

    # The authenticated tap of the server that serves a download URL.
    def self.tap_url(url)
      uri = URI(url)
      host = uri.host.sub(/\Adl\./, "brew.")
      port = uri.port == uri.default_port ? "" : ":#{uri.port}"
      "#{uri.scheme}://#{host}#{port}/private/tap.git"
    end

    # HOMEBREW_BUILDHOST_TOKEN first, then the Authorization header git sends to the tap.
    def self.authorization(tap)
      token = ENV["HOMEBREW_BUILDHOST_TOKEN"].to_s
      return "Authorization: Bearer #{token}" unless token.empty?

      out = IO.popen(["git", "config", "--get-urlmatch", "http.extraHeader", tap], err: File::NULL, &:read)
      out.to_s.lines.map(&:strip).find { |line| line.match?(/\AAuthorization:/i) }
    rescue SystemCallError
      nil
    end
  end
end
