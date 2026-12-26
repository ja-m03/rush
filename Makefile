# Thin wrapper. Every target is `node scripts/rush.mjs <target>`, which also
# works on machines without make.
RUSH := node scripts/rush.mjs
TARGETS := bootstrap doctor demo replay up down provider smoke test integration duel mutate e2e recover line audience corrupt release-check candidate faults ci

.PHONY: $(TARGETS) verify reconcile drill export scenario bench site
$(TARGETS):
	$(RUSH) $@

# make site BASE=/rush
site:
	$(RUSH) site $(if $(BASE),--base $(BASE))

scenario:
	$(RUSH) scenario $(NAME)

# make bench PROFILE=release SEED=42 CONFIRM_HEAVY=1
bench:
	$(RUSH) bench $(addprefix PROFILE=,$(PROFILE)) $(addprefix SEED=,$(SEED)) $(addprefix CONFIRM_HEAVY=,$(CONFIRM_HEAVY))

drill:
	$(RUSH) drill $(NAME)

verify:
	$(RUSH) verify $(RUN)

reconcile:
	$(RUSH) reconcile $(RUN)

export:
	$(RUSH) export $(RUN)
