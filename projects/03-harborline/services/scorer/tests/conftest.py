import pytest

from harborline_scorer.model import train


@pytest.fixture(scope="session")
def model():
    return train()  # full seeded training, a few seconds
