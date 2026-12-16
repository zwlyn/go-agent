import unittest
from allocation import allocate_cents

class AllocationTests(unittest.TestCase):
    def test_equal(self):
        self.assertEqual(allocate_cents(5, [1, 1, 1]), [2, 2, 1])
    def test_weighted(self):
        self.assertEqual(allocate_cents(11, [1, 2, 3]), [2, 4, 5])
    def test_zero(self):
        self.assertEqual(allocate_cents(0, [0, 0]), [0, 0])
    def test_negative(self):
        with self.assertRaises(ValueError):
            allocate_cents(-1, [1])
    def test_input_unchanged(self):
        weights = [3, 1, 2]
        allocate_cents(10, weights)
        self.assertEqual(weights, [3, 1, 2])
