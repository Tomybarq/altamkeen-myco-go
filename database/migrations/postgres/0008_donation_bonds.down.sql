DROP TABLE IF EXISTS bond_items;
DROP FUNCTION IF EXISTS bond_items_balance_check();
DROP FUNCTION IF EXISTS bond_items_immutable();
DROP TABLE IF EXISTS donation_bonds;
DROP FUNCTION IF EXISTS donation_bonds_guard();
DROP FUNCTION IF EXISTS next_bond_number(bigint);
DROP TABLE IF EXISTS bond_number_sequences;
