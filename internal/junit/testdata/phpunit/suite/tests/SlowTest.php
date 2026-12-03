<?php
declare(strict_types=1);

use PHPUnit\Framework\TestCase;

final class SlowTest extends TestCase
{
    public function testWaits(): void
    {
        usleep(150_000);
        $this->assertTrue(true);
    }
}
