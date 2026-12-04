# Loads the private download strategy against a stand-in CurlDownloadStrategy
# and prints the headers it sends, or the error its fetch raises.
# Usage: ruby brew-strategy-driver.rb <strategy.rb> <download url>

class CurlDownloadStrategy
  attr_reader :url, :meta

  def initialize(url, _name, _version, **meta)
    @url = url
    @meta = meta
  end

  def fetch(timeout: nil)
    "fetched"
  end
end

load ARGV[0]

strategy = BuildhostCurlDownloadStrategy.new(ARGV[1], "myapp", "1.0.0")
begin
  strategy.fetch
  Array(strategy.meta[:headers]).each { |h| puts "header=#{h}" }
rescue RuntimeError => e
  puts "error=#{e.message}"
end
