import unittest

from support import render


class TestSupport(unittest.TestCase):
    def setUp(self):
        self.config = {"repository": "https://github.com/example/repo",
                       "donations": []}

    def output(self):
        return "\n".join(value if isinstance(value, str) else value[1]
                         for _, value in render(self.config))

    def test_no_paid_options(self):
        text = self.output()
        self.assertIn("Star on GitHub", text)
        self.assertNotRegex(text, r"custom:|Donate via|VPS")

    def test_donations(self):
        self.config["donations"].append({"name": "Coffee", "url": "https://coffee.example/?a=1&b=2"})
        text = self.output()
        for value in ['custom: ["https://coffee.example/?a=1&b=2"]', "Donate via Coffee",
                      "Поддержать через Coffee", "?a=1&amp;b=2", 'rel="noopener noreferrer"']:
            self.assertIn(value, text)

    def test_unsafe_links(self):
        for target in ["javascript:alert(1)", "http://host.example", "https://user:pass@host.example",
                       "https://host.example/\nextra"]:
            with self.subTest(target=target), self.assertRaises(ValueError):
                self.config["donations"] = [{"name": "Coffee", "url": target}]
                self.output()
