<?php
declare(strict_types=1);

use PHPUnit\Framework\TestCase;

final class FailsTest extends TestCase
{
    public function testPasses(): void
    {
        $this->assertTrue(true);
    }

    public function testFails(): void
    {
        $this->assertSame(2, 1);
    }
}
