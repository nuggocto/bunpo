require "minitest/autorun"

class SlowTest < Minitest::Test
  def test_waits
    sleep 0.15
  end
end
