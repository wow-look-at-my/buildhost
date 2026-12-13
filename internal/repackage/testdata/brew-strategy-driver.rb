# Loads the download strategies against a stand-in CurlDownloadStrategy.
# Mode "private" prints the headers the private strategy sends, or the error
# its fetch raises. Mode "curl" prints the curl arguments of a download.
# Usage: ruby brew-strategy-driver.rb <mode> <download strategy.rb> <private strategy.rb> <download url>

class CurlDownloadStrategy
  attr_reader :url, :meta

  def initialize(url, _name, _version, **meta)
    @url = url
    @meta = meta
  end

  def fetch(timeout: nil)
    "fetched"
  end

  # The real method runs curl. This one returns what it would run.
  def curl(*args, **_options)
    args
  end
end

mode, download_strategy, private_strategy, url = ARGV
load download_strategy
load private_strategy

if mode == "curl"
  [CompressedCurlDownloadStrategy, BuildhostCurlDownloadStrategy].each do |klass|
    strategy = klass.new(url, "myapp", "1.0.0")
    puts "#{klass}=#{strategy.curl("--location", "--output", "out", url).join(" ")}"
    resumed = strategy.curl("--continue-at", "-", "--dump-header", "-", "--output", "out", url)
    puts "#{klass} resumed=#{resumed.join(" ")}"
  end
  exit
end

strategy = BuildhostCurlDownloadStrategy.new(url, "myapp", "1.0.0")
begin
  strategy.fetch
  Array(strategy.meta[:headers]).each { |h| puts "header=#{h}" }
rescue RuntimeError => e
  puts "error=#{e.message}"
end
