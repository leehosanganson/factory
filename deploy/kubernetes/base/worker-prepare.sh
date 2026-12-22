# Makes the Worker's private folders and its first Git repository. Safe to repeat.
set -eu
umask 077
cd /var/lib/factory
mkdir -p state pi claude projects checkouts
chmod 0700 state pi claude projects checkouts
if [ ! -e checkouts/local ]; then
	# Built aside and moved into place, so a stopped Pod leaves no half-made repository.
	rm -rf checkouts/.new
	git init --quiet --initial-branch=main checkouts/.new
	printf '# Factory local workspace\n\nFactory Workers change this repository. Replace it with your own project if you like.\n' > checkouts/.new/README.md
	git -C checkouts/.new add README.md
	git -C checkouts/.new -c user.name=Factory -c user.email=factory@localhost -c gc.auto=0 -c maintenance.auto=false commit --quiet -m 'Initial commit'
	mv checkouts/.new checkouts/local
fi
