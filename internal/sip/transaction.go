package sip

import sips "github.com/emiago/sipgo/sip"

type guardedTransaction struct{ sips.ServerTransaction }

func (tx guardedTransaction) Respond(res *sips.Response) error {
	// sipgo's ACK retransmission loop relies on Respond failing after termination.
	select {
	case <-tx.Done():
		if err := tx.Err(); err != nil {
			return err
		}
		return sips.ErrTransactionTerminated
	default:
		return tx.ServerTransaction.Respond(res)
	}
}
