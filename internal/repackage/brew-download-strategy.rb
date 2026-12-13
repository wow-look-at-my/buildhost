# Download strategy that asks for standard HTTP compression. Homebrew's curl
# call sends no Accept-Encoding. This adds curl's --compressed flag, so curl
# sends one and decodes the Content-Encoding of the response as it writes.
# The cached file is the binary itself, and the sha256 below is its checksum.
# The formula also works without this class: the URL then serves the same
# bytes with no compression.
unless defined?(CompressedCurlDownloadStrategy)
  class CompressedCurlDownloadStrategy < CurlDownloadStrategy
    def curl(*args, **options)
      # A byte range of a compressed body cannot be decoded, so a download never resumes.
      if (resume = args.index("--continue-at"))
        args = args[0...resume] + args[(resume + 2)..]
      end
      super("--compressed", *args, **options)
    end
  end
end
