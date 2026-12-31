"""Print the reviewable part of Red Hat's Product Signing Keys page from stdin."""

import sys
from html.parser import HTMLParser


class KeyInventory(HTMLParser):
    # Keep the introduction, release keys, and any new sections (e.g. revocations).
    other_sections = {"beta-package", "dev-package", "other-products", "certificates"}

    def __init__(self):
        super().__init__()
        self.in_article = False
        self.skipped_divs = 0
        self.hidden_tag = None
        self.saw_release_section = False
        self.text = []

    def handle_starttag(self, tag, attrs):
        if tag == "article":
            self.in_article = True
        if not self.in_article:
            return
        if tag == "footer":
            self.in_article = False
            return
        attrs = dict(attrs)
        if tag == "div":
            if self.skipped_divs or attrs.get("id") in self.other_sections:
                self.skipped_divs += 1
            elif attrs.get("id") == "release-package":
                self.saw_release_section = True
        if self.skipped_divs:
            return
        if tag in ("script", "style"):
            self.hidden_tag = tag
        elif tag == "a" and "href" in attrs:
            self.text.append(f" <{attrs['href']}> ")
        elif tag in ("div", "p", "li", "h1", "h2", "h3", "pre"):
            self.text.append("\n")
        elif tag == "br":
            self.text.append(" ")

    def handle_endtag(self, tag):
        if tag == "article":
            self.in_article = False
        elif tag == "div" and self.skipped_divs:
            self.skipped_divs -= 1
        elif tag == self.hidden_tag:
            self.hidden_tag = None

    def handle_data(self, data):
        if self.in_article and not self.skipped_divs and not self.hidden_tag:
            self.text.append(data.replace("\n", " "))


def inventory(page):
    parser = KeyInventory()
    parser.feed(page)
    parser.close()
    if not parser.saw_release_section:
        raise ValueError("Red Hat's Release Package Signing section is missing")
    lines = (" ".join(line.split()) for line in "".join(parser.text).splitlines())
    return "\n".join(line for line in lines if line)


if __name__ == "__main__":
    print(inventory(sys.stdin.read()))
