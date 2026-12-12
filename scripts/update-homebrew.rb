# Update only the stable source pin. Never evaluate the tap's Ruby code here.
tag, revision, path = ARGV
abort "Usage: ruby scripts/update-homebrew.rb TAG COMMIT FORMULA" unless ARGV.length == 3

def release_version(tag)
  abort "Invalid stable tag: #{tag}" unless tag.match?(/\Av(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}\z/)
  Gem::Version.new(tag.delete_prefix("v"))
end

target = release_version(tag)
abort "Expected a full commit SHA" unless revision.match?(/\A[0-9a-f]{40}\z/)

formula = File.read(path)
pin = %r{^  url "https://github\.com/tombell/dragoon\.git",\n +tag: +"([^"]+)",\n +revision: +"([0-9a-f]{40})"$}
pins = formula.scan(pin)
abort "Expected one stable Dragoon source pin in #{path}" unless pins.size == 1
current_tag, current_revision = pins.first
current = release_version(current_tag)

if target < current
  puts "Skipping #{tag} because the tap already has #{current_tag}"
elsif target == current
  abort "#{tag} is already pinned to a different commit" unless revision == current_revision
  puts "The tap already has #{tag}"
else
  updated = formula.sub(pin) { |source| source.sub(current_tag, tag).sub(current_revision, revision) }
  File.write(path, updated)
end
