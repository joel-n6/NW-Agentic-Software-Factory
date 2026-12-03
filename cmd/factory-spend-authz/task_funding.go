package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func taskFundingCommand(ctx context.Context, action string, fs *flag.FlagSet, state *string, args []string) error {
	poolPath := fs.String("pool", "", "Owner-selected aggregate spending pool JSON")
	poolSHA := fs.String("pool-sha256", "", "SHA-256 of the owner-selected pool file")
	releaseSHA := fs.String("release-sha256", "", "Reviewed release SHA-256")
	enrollmentPath := fs.String("enrollment", "", "Exact one-launch spend enrollment JSON")
	enrollmentSHA := fs.String("enrollment-sha256", "", "Reviewed SHA-256 of that enrollment file")
	verify := action == "verify-task-funding"
	var receiptPath, receiptSHA string
	childState := fs.String("child-state", "", "Exact child pool directory")
	if verify {
		fs.StringVar(&receiptPath, "parent-receipt", "", "Original owner funding receipt")
		fs.StringVar(&receiptSHA, "parent-receipt-sha256", "", "SHA-256 of the original receipt file")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *state == "" {
		return errors.New("supply the exact release, enrollment and parent funding configuration")
	}
	var receipt spend.TaskFundingReceipt
	var err error
	if verify {
		var funding spend.FundingAuthority
		_, funding, err = verifyFundingForServe(ctx, *state, *childState, *poolPath, *poolSHA, *releaseSHA,
			*enrollmentPath, *enrollmentSHA, receiptPath, receiptSHA)
		receipt = funding.Receipt
	} else {
		pool, e, loadErr := fundingInputs(*poolPath, *poolSHA, *enrollmentPath, *enrollmentSHA)
		if loadErr != nil {
			return loadErr
		}
		receipt, err = spend.FundTask(ctx, *state, pool, *childState, e, *releaseSHA, *enrollmentSHA)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func fundingInputs(poolPath, poolSHA, enrollmentPath, enrollmentSHA string) (spend.Pool, spend.PendingEnrollment, error) {
	var pool spend.Pool
	var e spend.PendingEnrollment
	if err := jsoninput.LoadPinned(poolPath, poolSHA, &pool); err != nil {
		return pool, e, err
	}
	err := jsoninput.LoadPinned(enrollmentPath, enrollmentSHA, &e)
	return pool, e, err
}

func verifyFundingForServe(ctx context.Context, state, childState, poolPath, poolSHA, releaseSHA, enrollmentPath, enrollmentSHA, receiptPath, receiptSHA string) (spend.PendingEnrollment, spend.FundingAuthority, error) {
	pool, e, err := fundingInputs(poolPath, poolSHA, enrollmentPath, enrollmentSHA)
	if err != nil {
		return e, spend.FundingAuthority{}, err
	}
	var expected spend.TaskFundingReceipt
	if err := jsoninput.LoadPinned(receiptPath, receiptSHA, &expected); err != nil {
		return e, spend.FundingAuthority{}, err
	}
	receipt, err := spend.VerifyTaskFunding(ctx, state, pool, childState, e, releaseSHA, enrollmentSHA)
	if err != nil {
		return e, spend.FundingAuthority{}, err
	}
	if receipt != expected {
		return e, spend.FundingAuthority{}, errors.New("receipt differs from the parent ledger reservation")
	}
	return e, spend.FundingAuthority{State: state, Pool: pool, Receipt: receipt}, nil
}
