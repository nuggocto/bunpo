package com.example;

import org.junit.jupiter.api.Test;

class SlowTest {
  @Test
  void waits() throws InterruptedException {
    Thread.sleep(150);
  }
}
