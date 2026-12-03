package com.example.sub;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class FailsTest {
  @Test
  void passes() {
    assertEquals(1, 1);
  }

  @Test
  void fails() {
    assertEquals(2, 1);
  }
}
