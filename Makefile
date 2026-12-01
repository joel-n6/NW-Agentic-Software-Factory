.PHONY: check
check:
	python3 scripts/check_docs.py
	python3 -m unittest discover -s tests -p 'test_*.py'
